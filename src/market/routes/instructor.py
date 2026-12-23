from uuid import UUID

from fastapi import APIRouter

from market.db import Db
from market.openapi import responses
from market.routes.auth import Instructor
from market.routes.parameters import Cursor, Limit
from market.schemas import CourseInput, CourseUpdate, InstructorCourse, Page
from market.services import authoring

router = APIRouter(prefix="/v1/instructor/courses", tags=["instructor"])


@router.get(
    "",
    operation_id="listOwnCourses",
    summary="Own courses in every status",
    responses=responses(200, 401, 403, 422),
)
def list_own_courses(
    caller: Instructor, db: Db, cursor: Cursor = None, limit: Limit = 20
) -> Page[InstructorCourse]:
    return authoring.list_own(db, caller.user_id, cursor, limit)


@router.post(
    "",
    operation_id="createCourse",
    summary="Start a draft",
    status_code=201,
    responses=responses(201, 401, 403, 422),
)
def create_course(body: CourseInput, caller: Instructor, db: Db) -> InstructorCourse:
    return authoring.create(db, caller.user_id, body)


@router.get(
    "/{course_id}",
    operation_id="getOwnCourse",
    summary="One own course",
    responses=responses(200, 401, 403, 404, 422),
)
def get_own_course(course_id: UUID, caller: Instructor, db: Db) -> InstructorCourse:
    return authoring.get_own(db, caller.user_id, course_id)


@router.put(
    "/{course_id}",
    operation_id="updateCourse",
    summary="Replace the content",
    responses=responses(200, 401, 403, 404, 409, 422),
)
def update_course(
    course_id: UUID, body: CourseUpdate, caller: Instructor, db: Db
) -> InstructorCourse:
    return authoring.update(db, caller.user_id, course_id, body)


@router.post(
    "/{course_id}/publish",
    operation_id="publishCourse",
    summary="Publish a draft. Needs a price and one lesson",
    responses=responses(200, 401, 403, 404, 409, 422),
)
def publish_course(course_id: UUID, caller: Instructor, db: Db) -> InstructorCourse:
    return authoring.publish(db, caller.user_id, course_id)


@router.post(
    "/{course_id}/withdraw",
    operation_id="withdrawCourse",
    summary="Stop selling. Owners keep access",
    responses=responses(200, 401, 403, 404, 409, 422),
)
def withdraw_course(course_id: UUID, caller: Instructor, db: Db) -> InstructorCourse:
    return authoring.withdraw(db, caller.user_id, course_id)
