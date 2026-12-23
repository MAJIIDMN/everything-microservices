from collections.abc import Iterable, Sequence
from uuid import UUID

from sqlalchemy import Select, delete, select
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.orm import Session, selectinload

from market import clock
from market.models import CartItem, Course, Order
from market.repositories.catalog import for_card


def cart_courses(db: Session, user_id: UUID) -> Sequence[Course]:
    query = for_card().join(CartItem, CartItem.course_id == Course.id)
    in_cart = query.where(CartItem.user_id == user_id)
    return db.scalars(in_cart.order_by(CartItem.added_at, CartItem.course_id)).all()


def add_to_cart(db: Session, user_id: UUID, course_id: UUID) -> None:
    row = {"user_id": user_id, "course_id": course_id, "added_at": clock.now()}
    db.execute(insert(CartItem).values(row).on_conflict_do_nothing())


def remove_from_cart(db: Session, user_id: UUID, course_ids: Iterable[UUID]) -> None:
    mine = CartItem.user_id == user_id
    db.execute(delete(CartItem).where(mine, CartItem.course_id.in_(course_ids)))


def _orders() -> Select[Order]:
    query = select(Order).options(selectinload(Order.lines), selectinload(Order.payments))
    # A request may read an order twice, and a webhook may change it in between.
    return query.execution_options(populate_existing=True)


def _own_orders(user_id: UUID) -> Select[Order]:
    return _orders().where(Order.user_id == user_id)


def own_order(db: Session, user_id: UUID, order_id: UUID, *, lock: bool = False) -> Order | None:
    query = _own_orders(user_id).where(Order.id == order_id)
    if lock:
        query = query.with_for_update(of=Order, key_share=True)
    return db.scalar(query)


def lock_order(db: Session, order_id: UUID) -> Order:
    query = _orders().where(Order.id == order_id)
    return db.scalars(query.with_for_update(of=Order, key_share=True)).one()


def order_by_key(db: Session, user_id: UUID, key: UUID) -> Order | None:
    return db.scalar(_own_orders(user_id).where(Order.idempotency_key == key))


def own_orders(db: Session, user_id: UUID, before: UUID | None, limit: int) -> Sequence[Order]:
    query = _own_orders(user_id).order_by(Order.id.desc()).limit(limit + 1)
    if before is not None:
        query = query.where(Order.id < before)
    return db.scalars(query).all()
