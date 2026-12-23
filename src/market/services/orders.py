import hashlib
from datetime import timedelta
from uuid import UUID

from sqlalchemy.orm import Session

from market import clock, models
from market.errors import Problem
from market.ids import uuid7
from market.models import CURRENCY
from market.pagination import cut_page, decode_id_cursor, encode_id_cursor
from market.repositories import accounts, learning, orders
from market.schemas import CreateOrderRequest, Money, Order, OrderLine, Page, Payment

REFUND_PERIOD = timedelta(days=14)


def show(order: models.Order) -> Order:
    def money(amount: int) -> Money:
        return Money(amount_minor=amount, currency=order.currency)

    payment = order.payments[-1] if order.payments else None
    refundable = order.status == "completed" and order.completed_at
    return Order(
        id=order.id,
        status=order.status,
        lines=[
            OrderLine(course_id=x.course_id, title=x.title, price=money(x.price_minor))
            for x in order.lines
        ],
        total=money(order.total_minor),
        payment=Payment.model_validate(payment) if payment else None,
        created_at=order.created_at,
        expires_at=order.expires_at if order.status == "pending_payment" else None,
        refundable_until=refundable + REFUND_PERIOD if refundable else None,
    )


def create(
    db: Session, user_id: UUID, key: UUID, request: CreateOrderRequest, time_to_pay: timedelta
) -> Order:
    request_hash = hashlib.sha256(request.model_dump_json().encode()).digest()
    with db.begin():
        # One checkout at a time per learner. A repeated call waits here and finds the order.
        accounts.lock_user(db, user_id)
        first = orders.order_by_key(db, user_id, key)
        if first is not None:
            if first.request_hash != request_hash:
                raise Problem("idempotency_key_reused")
            return show(first)

        courses = orders.cart_courses(db, user_id)
        if not courses:
            raise Problem("cart_empty")
        if any(course.status != "published" for course in courses):
            raise Problem("course_unavailable")
        if learning.any_owned(db, user_id, [course.id for course in courses]):
            raise Problem("already_enrolled")
        total = Money(amount_minor=sum(x.price_minor for x in courses), currency=CURRENCY)
        if total != request.expected_total:
            raise Problem("price_changed")

        now = clock.now()
        order = models.Order(
            id=uuid7(),
            user_id=user_id,
            status="pending_payment",
            total_minor=total.amount_minor,
            currency=total.currency,
            idempotency_key=key,
            request_hash=request_hash,
            created_at=now,
            expires_at=now + time_to_pay,
            payments=[],
            lines=[
                models.OrderLine(course_id=x.id, title=x.title, price_minor=x.price_minor)
                for x in sorted(courses, key=lambda course: course.id)
            ],
        )
        db.add(order)
        orders.remove_from_cart(db, user_id, [course.id for course in courses])
        return show(order)


def require_own(db: Session, user_id: UUID, order_id: UUID, *, lock: bool = False) -> models.Order:
    order = orders.own_order(db, user_id, order_id, lock=lock)
    if order is None:
        raise Problem("not_found")
    return order


def get_own(db: Session, user_id: UUID, order_id: UUID) -> Order:
    with db.begin():
        return show(require_own(db, user_id, order_id))


def list_own(db: Session, user_id: UUID, cursor: str | None, limit: int) -> Page[Order]:
    before = decode_id_cursor(cursor)
    with db.begin():
        rows = orders.own_orders(db, user_id, before, limit)
        page, next_cursor = cut_page(rows, limit, encode_id_cursor)
        return Page(items=[show(order) for order in page], next_cursor=next_cursor)


def cancel(db: Session, user_id: UUID, order_id: UUID) -> Order:
    with db.begin():
        order = require_own(db, user_id, order_id, lock=True)
        if order.status not in ("pending_payment", "cancelled"):
            raise Problem("order_already_paid")
        if order.status == "pending_payment":
            if any(payment.status == "processing" for payment in order.payments):
                raise Problem("payment_in_progress")
            order.status = "cancelled"
        return show(order)


def expire_unpaid(db: Session) -> None:
    """Also while a payment is processing: a capture that comes later is refunded."""
    with db.begin():
        orders.cancel_expired(db, clock.now(), limit=500)
