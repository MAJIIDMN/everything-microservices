from typing import Annotated, Literal

from fastapi import APIRouter, Query
from pydantic.json_schema import SkipJsonSchema

from market.db import Db
from market.openapi import responses
from market.repositories.catalog import CourseFilter
from market.routes.parameters import Cursor, Limit
from market.schemas import Categories, Course, CourseCard, Level, NotNegative, Page, Text
from market.services import catalog

router = APIRouter(prefix="/v1", tags=["catalog"])


@router.get(
    "/categories",
    operation_id="listCategories",
    summary="All categories",
    responses=responses(),
)
def list_categories(db: Db) -> Categories:
    return Categories(items=catalog.list_categories(db))


@router.get(
    "/courses",
    operation_id="listCourses",
    summary="Browse and search published courses",
    responses=responses(200, 422),
)
def list_courses(
    db: Db,
    q: Annotated[Text | SkipJsonSchema[None], Query(min_length=1, max_length=100)] = None,
    category: Annotated[Text | SkipJsonSchema[None], Query(description="Category slug")] = None,
    level: Annotated[Level | SkipJsonSchema[None], Query()] = None,
    max_price_minor: Annotated[NotNegative | SkipJsonSchema[None], Query()] = None,
    sort: Literal["relevance", "newest", "rating", "price_asc", "price_desc"] = "newest",
    cursor: Cursor = None,
    limit: Limit = 20,
) -> Page[CourseCard]:
    wanted = CourseFilter(q, category, level, max_price_minor)
    return catalog.list_courses(db, wanted, sort, cursor, limit)


@router.get(
    "/courses/{slug}",
    operation_id="getCourse",
    summary="Course page",
    responses=responses(200, 404, 422),
)
def get_course(slug: Text, db: Db) -> Course:
    return catalog.get_course(db, slug)
