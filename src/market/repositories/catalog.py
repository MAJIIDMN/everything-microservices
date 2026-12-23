from collections.abc import Collection, Sequence
from dataclasses import dataclass
from typing import Any
from uuid import UUID

from sqlalchemy import ColumnElement, Float, Select, cast, func, select, tuple_
from sqlalchemy.orm import Session, joinedload, selectinload

from market.models import Category, Course
from market.pagination import After

RATING = func.coalesce(Course.rating_avg, 0)


@dataclass(frozen=True)
class CourseFilter:
    q: str | None = None
    category: str | None = None
    level: str | None = None
    max_price_minor: int | None = None


def categories(db: Session) -> Sequence[Category]:
    return db.scalars(select(Category).order_by(Category.name)).all()


def for_card() -> Select[Course]:
    return select(Course).options(joinedload(Course.category), joinedload(Course.instructor))


def published_course(db: Session, slug: str) -> Course | None:
    query = for_card().options(selectinload(Course.lessons))
    return db.scalar(query.where(Course.slug == slug, Course.status == "published"))


def all_published(db: Session, course_ids: Collection[UUID]) -> bool:
    published = Course.id.in_(course_ids) & (Course.status == "published")
    return db.scalar(select(func.count()).where(published)) == len(course_ids)


def published_courses(
    db: Session, wanted: CourseFilter, sort: str, after: After[Any], limit: int
) -> list[tuple[Course, Any]]:
    """Courses with the value they are sorted by."""
    search = func.websearch_to_tsquery("english", wanted.q)
    keys: dict[str, ColumnElement[Any]] = {
        "newest": Course.published_at.expression,
        "rating": RATING,
        "price_asc": Course.price_minor.expression,
        "price_desc": Course.price_minor.expression,
        "relevance": cast(func.ts_rank(Course.search, search), Float),
    }
    key = keys[sort]
    query = for_card().add_columns(key).where(Course.status == "published")
    if wanted.q is not None:
        query = query.where(Course.search.op("@@")(search))
    if wanted.category is not None:
        slug = select(Category.id).where(Category.slug == wanted.category)
        query = query.where(Course.category_id == slug.scalar_subquery())
    if wanted.level is not None:
        query = query.where(Course.level == wanted.level)
    if wanted.max_price_minor is not None:
        # The column is a 32-bit integer, and a higher limit excludes nothing.
        query = query.where(Course.price_minor <= min(wanted.max_price_minor, 2**31 - 1))
    row = tuple_(key, Course.id)
    ascending = sort == "price_asc"
    if after is not None:
        query = query.where(row > after if ascending else row < after)
    order = (key, Course.id) if ascending else (key.desc(), Course.id.desc())
    rows = db.execute(query.order_by(*order).limit(limit + 1))
    return [(course, value) for course, value in rows]
