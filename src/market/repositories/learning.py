from collections.abc import Iterable, Sequence
from uuid import UUID

from sqlalchemy import select, update
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.orm import Session

from market import clock
from market.models import Course, Enrolment


def any_owned(db: Session, user_id: UUID, course_ids: Iterable[UUID]) -> bool:
    mine = (Enrolment.user_id == user_id) & (Enrolment.status == "active")
    query = select(Enrolment.course_id).where(mine, Enrolment.course_id.in_(course_ids))
    return db.scalars(query.limit(1)).first() is not None


def lock_courses(db: Session, course_ids: Iterable[UUID]) -> Sequence[Course]:
    """In the order of their ids, so that two orders cannot wait for each other."""
    query = select(Course).where(Course.id.in_(course_ids)).order_by(Course.id)
    fresh = query.execution_options(populate_existing=True)
    return db.scalars(fresh.with_for_update(key_share=True)).all()


def enrol(db: Session, user_id: UUID, order_id: UUID, course_ids: Iterable[UUID]) -> None:
    values = {"order_id": order_id, "status": "active", "granted_at": clock.now()}
    rows = [{"user_id": user_id, "course_id": course_id, **values} for course_id in course_ids]
    statement = insert(Enrolment).values(rows)
    key = [Enrolment.user_id, Enrolment.course_id]
    db.execute(statement.on_conflict_do_update(index_elements=key, set_=values))


def revoke(db: Session, order_id: UUID) -> list[UUID]:
    """The courses that this order gave access to until now."""
    active = (Enrolment.order_id == order_id) & (Enrolment.status == "active")
    statement = update(Enrolment).where(active).values(status="revoked")
    return list(db.scalars(statement.returning(Enrolment.course_id)))
