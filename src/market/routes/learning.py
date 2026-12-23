from uuid import UUID

from fastapi import APIRouter

from market.db import Db
from market.openapi import responses
from market.routes.auth import SignedInUser
from market.routes.parameters import Cursor, Limit
from market.schemas import LibraryItem, OwnedCourse, Page, Progress, Review, ReviewRequest
from market.services import learning

router = APIRouter(prefix="/v1", tags=["learning"])


@router.get(
    "/courses/{course_id}/reviews",
    operation_id="listReviews",
    summary="Reviews of a course, newest first",
    responses=responses(200, 404, 422),
)
def list_reviews(course_id: UUID, db: Db, cursor: Cursor = None, limit: Limit = 20) -> Page[Review]:
    return learning.list_reviews(db, course_id, cursor, limit)


@router.post(
    "/courses/{course_id}/reviews",
    operation_id="createReview",
    summary="Review a course you are enrolled in",
    status_code=201,
    responses=responses(201, 401, 403, 404, 409, 422),
)
def create_review(course_id: UUID, body: ReviewRequest, caller: SignedInUser, db: Db) -> Review:
    return learning.create_review(db, caller.user_id, course_id, body)


@router.get(
    "/library",
    operation_id="getLibrary",
    summary="Courses the user owns",
    responses=responses(200, 401, 422),
)
def get_library(
    caller: SignedInUser, db: Db, cursor: Cursor = None, limit: Limit = 20
) -> Page[LibraryItem]:
    return learning.list_library(db, caller.user_id, cursor, limit)


@router.get(
    "/library/{course_id}",
    operation_id="getOwnedCourse",
    summary="Lessons with their text and progress",
    responses=responses(200, 401, 404, 422),
)
def get_owned_course(course_id: UUID, caller: SignedInUser, db: Db) -> OwnedCourse:
    return learning.get_owned(db, caller.user_id, course_id)


@router.put(
    "/library/{course_id}/lessons/{lesson_id}/completion",
    operation_id="completeLesson",
    summary="Mark a lesson as done",
    responses=responses(200, 401, 404, 422),
)
def complete_lesson(course_id: UUID, lesson_id: UUID, caller: SignedInUser, db: Db) -> Progress:
    return learning.set_completed(db, caller.user_id, course_id, lesson_id, completed=True)


@router.delete(
    "/library/{course_id}/lessons/{lesson_id}/completion",
    operation_id="reopenLesson",
    summary="Mark a lesson as not done",
    responses=responses(200, 401, 404, 422),
)
def reopen_lesson(course_id: UUID, lesson_id: UUID, caller: SignedInUser, db: Db) -> Progress:
    return learning.set_completed(db, caller.user_id, course_id, lesson_id, completed=False)
