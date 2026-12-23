from collections.abc import Iterable, Sequence
from datetime import datetime
from decimal import Decimal
from uuid import UUID

from sqlalchemy import ScalarSelect, delete, func, select, tuple_, update
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.orm import Session, joinedload, selectinload, undefer

from market import clock
from market.models import Course, Enrolment, Lesson, Progress, Review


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


def _progress(user_id: UUID) -> tuple[ScalarSelect[int], ScalarSelect[int]]:
    """Completed and existing lessons of the course in the surrounding query."""
    existing = select(func.count()).select_from(Lesson).where(Lesson.course_id == Course.id)
    done = existing.join(Progress, Progress.lesson_id == Lesson.id)
    return (
        done.where(Progress.user_id == user_id).correlate(Course).scalar_subquery(),
        existing.correlate(Course).scalar_subquery(),
    )


def library(
    db: Session, user_id: UUID, after: tuple[datetime, UUID] | None, limit: int
) -> list[tuple[Course, datetime, int, int]]:
    place = tuple_(Enrolment.granted_at, Enrolment.course_id)
    query = (
        select(Course, Enrolment.granted_at, *_progress(user_id))
        .join(Enrolment, Enrolment.course_id == Course.id)
        .where(Enrolment.user_id == user_id, Enrolment.status == "active")
        .order_by(Enrolment.granted_at.desc(), Enrolment.course_id.desc())
        .limit(limit + 1)
    )
    if after is not None:
        query = query.where(place < after)
    return [(row[0], row[1], row[2], row[3]) for row in db.execute(query)]


def progress(db: Session, user_id: UUID, course_id: UUID) -> tuple[int, int]:
    done, existing = _progress(user_id)
    row = db.execute(select(done, existing).select_from(Course).where(Course.id == course_id)).one()
    return row[0], row[1]


def course_with_lessons(db: Session, course_id: UUID) -> Course:
    lessons = selectinload(Course.lessons).options(undefer(Lesson.body))
    return db.scalars(select(Course).options(lessons).where(Course.id == course_id)).one()


def has_lesson(db: Session, course_id: UUID, lesson_id: UUID) -> bool:
    query = select(Lesson.id).where(Lesson.id == lesson_id, Lesson.course_id == course_id)
    return db.scalar(query) is not None


def completed_lessons(db: Session, user_id: UUID, course_id: UUID) -> set[UUID]:
    query = select(Progress.lesson_id).join(Lesson, Lesson.id == Progress.lesson_id)
    mine = query.where(Progress.user_id == user_id, Lesson.course_id == course_id)
    return set(db.scalars(mine))


def complete(db: Session, user_id: UUID, lesson_id: UUID) -> None:
    row = {"user_id": user_id, "lesson_id": lesson_id, "completed_at": clock.now()}
    db.execute(insert(Progress).values(row).on_conflict_do_nothing())


def reopen(db: Session, user_id: UUID, lesson_id: UUID) -> None:
    mine = (Progress.user_id == user_id) & (Progress.lesson_id == lesson_id)
    db.execute(delete(Progress).where(mine))


def own_review(db: Session, user_id: UUID, course_id: UUID) -> Review | None:
    query = select(Review).options(joinedload(Review.author))
    return db.scalar(query.where(Review.user_id == user_id, Review.course_id == course_id))


def reviews(db: Session, course_id: UUID, before: UUID | None, limit: int) -> Sequence[Review]:
    query = select(Review).options(joinedload(Review.author)).where(Review.course_id == course_id)
    if before is not None:
        query = query.where(Review.id < before)
    return db.scalars(query.order_by(Review.id.desc()).limit(limit + 1)).all()


def average_rating(db: Session, course_id: UUID) -> tuple[Decimal, int]:
    query = select(func.round(func.avg(Review.rating), 2), func.count())
    row = db.execute(query.where(Review.course_id == course_id)).one()
    return row[0], row[1]
