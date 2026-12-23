from datetime import datetime
from decimal import Decimal
from typing import Annotated, Any

from pydantic import AwareDatetime, Field, TypeAdapter
from sqlalchemy.orm import Session

from market import models
from market.errors import Problem
from market.pagination import cut_page, decode_cursor, encode_cursor
from market.repositories import catalog
from market.repositories.catalog import CourseFilter
from market.schemas import Category, Course, CourseCard, LessonOutline, Money, Page, Rating

_price = TypeAdapter(Annotated[int, Field(ge=0, lt=2**31)])
CURSOR_VALUES: dict[str, TypeAdapter[Any]] = {
    "newest": TypeAdapter[datetime](AwareDatetime),
    "rating": TypeAdapter(Annotated[Decimal, Field(ge=0, le=5)]),
    "price_asc": _price,
    "price_desc": _price,
    "relevance": TypeAdapter(Annotated[float, Field(ge=0, le=1)]),
}


def _card_fields(course: models.Course) -> dict[str, Any]:
    average = None if course.rating_avg is None else float(course.rating_avg)
    return {
        "id": course.id,
        "slug": course.slug,
        "title": course.title,
        "summary": course.summary,
        "category": course.category.slug,
        "level": course.level,
        "price": Money(amount_minor=course.price_minor, currency=course.currency),
        "rating": Rating(average=average, count=course.rating_count),
        "instructor_name": course.instructor.display_name,
    }


def card(course: models.Course) -> CourseCard:
    return CourseCard(**_card_fields(course))


def list_categories(db: Session) -> list[Category]:
    with db.begin():
        return [Category.model_validate(category) for category in catalog.categories(db)]


def list_courses(
    db: Session, wanted: CourseFilter, sort: str, cursor: str | None, limit: int
) -> Page[CourseCard]:
    if sort == "relevance" and wanted.q is None:
        sort = "newest"
    after = decode_cursor(cursor, sort, CURSOR_VALUES[sort])
    with db.begin():
        rows = catalog.published_courses(db, wanted, sort, after, limit)
        page, next_cursor = cut_page(
            rows, limit, lambda row: encode_cursor(sort, row[1], row[0].id)
        )
        return Page(items=[card(course) for course, _ in page], next_cursor=next_cursor)


def get_course(db: Session, slug: str) -> Course:
    with db.begin():
        course = catalog.published_course(db, slug)
        if course is None:
            raise Problem("not_found")
        return Course(
            **_card_fields(course),
            description=course.description,
            lessons=[LessonOutline.model_validate(lesson) for lesson in course.lessons],
            published_at=course.published_at,
        )
