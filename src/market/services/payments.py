"""Paying an order.

Two rules keep the money right. The provider is called outside of transactions, after the
payment is stored. And whatever the provider reports goes through `_apply`, which locks the
order first and only moves a payment forward.
"""

import hashlib
import hmac
import logging
from datetime import timedelta
from uuid import UUID

from sqlalchemy.orm import Session

from market import clock, models, schemas
from market.errors import Problem
from market.ids import uuid7
from market.models import Payment
from market.provider import NoAnswer, NotReached, ProviderClient, UnknownToken
from market.repositories import catalog, orders, payments
from market.repositories import learning as enrolments
from market.services import learning
from market.services.orders import REFUND_PERIOD, get_own, require_own, show

log = logging.getLogger(__name__)

SIGNATURE_LIFE_S = 300
RETRY_AFTER_S = 30


def start(
    db: Session,
    provider: ProviderClient,
    user_id: UUID,
    order_id: UUID,
    token: str,
    check_after: timedelta,
) -> schemas.Order:
    payment = _open_payment(db, user_id, order_id, check_after)
    problem = None
    try:
        charge = provider.create_charge(
            str(payment.id), payment.amount_minor, payment.currency, token
        )
    except UnknownToken:
        _close_unsent(db, payment, "unknown_token")
        problem = Problem("validation_failed", errors=[("payment_token", "unknown")])
    except NotReached:
        _close_unsent(db, payment, "provider_unavailable")
        problem = Problem("payments_unavailable", retry_after=RETRY_AFTER_S)
    except NoAnswer:
        # There may be a charge. The payment stays open until the worker has asked.
        log.warning("no answer from the provider", extra={"fields": {"order_id": str(order_id)}})
    else:
        _store_charge_id(db, payment, charge.id)
    if problem:
        raise problem
    return get_own(db, user_id, order_id)


def _open_payment(db: Session, user_id: UUID, order_id: UUID, check_after: timedelta) -> Payment:
    with db.begin():
        order = require_own(db, user_id, order_id, lock=True)
        now = clock.now()
        if order.status == "cancelled":
            raise Problem("order_not_payable")
        if order.status != "pending_payment":
            raise Problem("order_already_paid")
        if any(payment.status == "processing" for payment in order.payments):
            raise Problem("payment_in_progress")
        if order.expires_at <= now:
            raise Problem("order_not_payable")
        course_ids = [line.course_id for line in order.lines]
        if not catalog.all_published(db, course_ids):
            raise Problem("course_unavailable")
        if enrolments.any_owned(db, user_id, course_ids):
            raise Problem("already_enrolled")
        payment = Payment(
            id=uuid7(),
            order_id=order.id,
            amount_minor=order.total_minor,
            currency=order.currency,
            status="processing",
            next_check_at=now + check_after,
            created_at=now,
            updated_at=now,
        )
        db.add(payment)
    return payment


def _close_unsent(db: Session, payment: Payment, failure_code: str) -> None:
    with db.begin():
        _apply(db, payment.order_id, payment.id, "failed", failure_code)


def _store_charge_id(db: Session, payment: Payment, charge_id: str) -> None:
    with db.begin():
        order = orders.lock_order(db, payment.order_id)
        _find(order, payment.id).provider_ref = charge_id
        db.flush()
        # A webhook can arrive before the answer that names the charge.
        for event in payments.events_of_charge(db, charge_id):
            status = event.type.removeprefix("charge.")
            _apply(db, order.id, payment.id, status, event.payload.get("failure_code"))


def _find(order: models.Order, payment_id: UUID) -> Payment:
    return next(payment for payment in order.payments if payment.id == payment_id)


def verify_signature(secret: str, timestamp: int, signature: str, body: bytes) -> None:
    message = str(timestamp).encode() + b"." + body
    expected = hmac.new(secret.encode(), message, hashlib.sha256).hexdigest()
    # Whole numbers: a float cannot hold every timestamp that somebody may send.
    age = int(clock.now().timestamp()) - timestamp
    valid = hmac.compare_digest(expected.encode(), signature.encode())
    if not valid or abs(age) > SIGNATURE_LIFE_S:
        raise Problem("unauthenticated")


def handle_event(db: Session, event: schemas.ProviderEvent) -> None:
    with db.begin():
        record = models.ProviderEvent(
            provider_event_id=event.id,
            type=event.type,
            charge_id=event.charge_id,
            payload=event.model_dump(mode="json"),
        )
        if not payments.record_event(db, record):
            return
        found = payments.payment_of_charge(db, event.charge_id)
        if found is None:
            # The answer that names the charge is still on its way, see _store_charge_id.
            log.warning("event for an unknown charge", extra={"fields": {"event_id": event.id}})
            return
        payment_id, order_id = found
        status = event.type.removeprefix("charge.")
        _apply(db, order_id, payment_id, status, event.failure_code)


def _apply(
    db: Session, order_id: UUID, payment_id: UUID, status: str, failure_code: str | None
) -> None:
    """Move a payment and its order to what the provider reports. Late reports do nothing."""
    order = orders.lock_order(db, order_id)
    payment = _find(order, payment_id)
    now = clock.now()
    if status == "failed" and payment.status == "processing":
        payment.status, payment.failure_code = "failed", failure_code
    elif status == "captured" and payment.status == "processing":
        payment.status = "captured"
        if order.status != "pending_payment":
            _request_refund(payment)
        elif learning.grant(db, order):
            order.status, order.completed_at = "completed", now
        else:
            order.status = "refund_pending"
            _request_refund(payment)
    elif status == "captured" and payment.status == "failed":
        # The money was taken for an attempt that counts as failed.
        _request_refund(payment)
    elif status == "refunded" and payment.status != "refunded":
        # An earlier attempt can be paid back while a later one has paid the order.
        paid_the_order = payment.status == "captured"
        payment.status = "refunded"
        if paid_the_order and order.status in ("completed", "refund_pending"):
            order.status = "refunded"
            learning.revoke(db, order)
    else:
        return
    payment.updated_at = now
    db.flush()


def _request_refund(payment: Payment) -> None:
    """The worker sends it to the provider."""
    payment.refund_requested_at = payment.next_check_at = clock.now()


def refund(db: Session, user_id: UUID, order_id: UUID, reason: str) -> schemas.Order:
    with db.begin():
        order = require_own(db, user_id, order_id, lock=True)
        if order.status == "refund_pending":
            return show(order)
        if order.status != "completed" or order.completed_at is None:
            raise Problem("refund_not_allowed", f"The order is {order.status}.")
        if clock.now() > order.completed_at + REFUND_PERIOD:
            raise Problem("refund_not_allowed", f"The {REFUND_PERIOD.days} days are over.")
        order.status, order.refund_reason = "refund_pending", reason
        _request_refund(next(x for x in order.payments if x.status == "captured"))
        return show(order)


def settle_due(db: Session, provider: ProviderClient, check_after: timedelta) -> None:
    """Send refunds, and ask about payments the provider did not report in time."""
    now = clock.now()
    with db.begin():
        due = payments.claim_unsettled(db, now, now + check_after, limit=20)
    for payment in due:
        fields = {"order_id": str(payment.order_id), "payment_id": str(payment.id)}
        try:
            _settle(db, provider, payment)
        except NoAnswer as error:
            log.warning("provider gave no answer: %s", error, extra={"fields": fields})
        except NotReached:
            log.warning("provider not reached", extra={"fields": fields})
            return


def _settle(db: Session, provider: ProviderClient, payment: Payment) -> None:
    if payment.refund_requested_at and payment.provider_ref:
        charge = provider.refund(payment.provider_ref)
        if charge.status == "refunded":
            with db.begin():
                _apply(db, payment.order_id, payment.id, "refunded", None)
        return
    found = provider.find_charge(str(payment.id))
    if found is None:
        with db.begin():
            _apply(db, payment.order_id, payment.id, "failed", "not_received")
        return
    with db.begin():
        order = orders.lock_order(db, payment.order_id)
        _find(order, payment.id).provider_ref = found.id
        db.flush()
        _apply(db, payment.order_id, payment.id, found.status, found.failure_code)
