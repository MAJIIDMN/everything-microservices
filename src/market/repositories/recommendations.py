from collections.abc import Collection, Sequence
from uuid import UUID

from sqlalchemy import func, select
from sqlalchemy.orm import Session, aliased

from market.models import Course, Enrolment, Order, OrderLine
from market.repositories.catalog import for_card


def owned_courses(db: Session, user_id: UUID) -> set[UUID]:
    query = select(Enrolment.course_id).where(Enrolment.user_id == user_id)
    return set(db.scalars(query.where(Enrolment.status == "active")))


def bought_together(
    db: Session, courses: Collection[UUID], hidden: Collection[UUID], limit: int
) -> Sequence[Course]:
    """What completed orders contain next to these courses, most frequent first."""
    here, other = aliased(OrderLine), aliased(OrderLine)
    pairs = (
        select(other.course_id, func.count().label("orders"))
        .select_from(here)
        .join(Order, Order.id == here.order_id)
        .join(other, other.order_id == here.order_id)
        .where(here.course_id.in_(courses), Order.status == "completed")
        .where(other.course_id.not_in(hidden))
        .group_by(other.course_id)
        .subquery()
    )
    query = for_card().join(pairs, pairs.c.course_id == Course.id)
    published = query.where(Course.status == "published")
    return db.scalars(published.order_by(pairs.c.orders.desc(), Course.id).limit(limit)).all()


def popular(db: Session, hidden: Collection[UUID], limit: int) -> Sequence[Course]:
    query = for_card().where(Course.status == "published", Course.id.not_in(hidden))
    order = (Course.sales.desc(), Course.published_at.desc(), Course.id.desc())
    return db.scalars(query.order_by(*order).limit(limit)).all()
