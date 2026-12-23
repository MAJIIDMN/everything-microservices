from datetime import datetime
from uuid import UUID

from sqlalchemy import select, text, update
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.orm import Session

from market import clock
from market.models import UNSETTLED, Payment, ProviderEvent


def record_event(db: Session, event: ProviderEvent) -> bool:
    """False when this event was here before."""
    values = {
        "provider_event_id": event.provider_event_id,
        "type": event.type,
        "charge_id": event.charge_id,
        "payload": event.payload,
        "received_at": clock.now(),
    }
    statement = insert(ProviderEvent).values(values).on_conflict_do_nothing()
    return db.scalar(statement.returning(ProviderEvent.provider_event_id)) is not None


def events_of_charge(db: Session, charge_id: str) -> list[ProviderEvent]:
    query = select(ProviderEvent).where(ProviderEvent.charge_id == charge_id)
    return list(db.scalars(query.order_by(ProviderEvent.received_at)))


def payment_of_charge(db: Session, charge_id: str) -> tuple[UUID, UUID] | None:
    """Payment id and order id, without a lock."""
    query = select(Payment.id, Payment.order_id).where(Payment.provider_ref == charge_id)
    row = db.execute(query).one_or_none()
    return row and (row[0], row[1])


def claim_unsettled(db: Session, now: datetime, next_check: datetime, limit: int) -> list[Payment]:
    """Payments to ask the provider about. No other worker gets them until `next_check`."""
    due = select(Payment.id).where(text(f"({UNSETTLED})"), Payment.next_check_at <= now)
    ids = due.order_by(Payment.next_check_at).limit(limit).with_for_update(skip_locked=True)
    statement = update(Payment).where(Payment.id.in_(ids)).values(next_check_at=next_check)
    return list(db.scalars(statement.returning(Payment)))
