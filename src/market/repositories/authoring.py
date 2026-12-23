from collections.abc import Sequence
from uuid import UUID

from sqlalchemy import Select, select
from sqlalchemy.orm import Session, joinedload, selectinload, undefer

from market.models import Category, Course, Lesson


def _own_courses(instructor_id: UUID) -> Select[Course]:
    lessons = selectinload(Course.lessons).options(undefer(Lesson.body))
    query = select(Course).options(joinedload(Course.category), lessons)
    return query.where(Course.instructor_id == instructor_id)


def own_courses(
    db: Session, instructor_id: UUID, before: UUID | None, limit: int
) -> Sequence[Course]:
    query = _own_courses(instructor_id).order_by(Course.id.desc()).limit(limit + 1)
    if before is not None:
        query = query.where(Course.id < before)
    return db.scalars(query).all()


def own_course(
    db: Session, instructor_id: UUID, course_id: UUID, *, lock: bool = False
) -> Course | None:
    query = _own_courses(instructor_id).where(Course.id == course_id)
    if lock:
        query = query.with_for_update(of=Course, key_share=True)
    return db.scalar(query)


def category_by_slug(db: Session, slug: str) -> Category | None:
    return db.scalar(select(Category).where(Category.slug == slug))
