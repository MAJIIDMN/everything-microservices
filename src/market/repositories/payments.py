from uuid import UUID

from sqlalchemy import select
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.orm import Session

from market import clock
from market.models import Payment, ProviderEvent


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
