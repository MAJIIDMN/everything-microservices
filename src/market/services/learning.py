from datetime import datetime
from uuid import UUID

from pydantic import AwareDatetime, TypeAdapter
from sqlalchemy.orm import Session

from market import clock, models
from market.errors import Problem
from market.ids import uuid7
from market.models import Course, Order
from market.pagination import (
    cut_page,
    decode_cursor,
    decode_id_cursor,
    encode_cursor,
    encode_id_cursor,
)
from market.repositories import accounts, learning
from market.schemas import (
    LibraryItem,
    OwnedCourse,
    OwnedLesson,
    Page,
    Progress,
    Review,
    ReviewRequest,
)

_granted_at = TypeAdapter[datetime](AwareDatetime)


def grant(db: Session, order: Order) -> bool:
    """Give access to all courses of a paid order, or to none when one of them is impossible."""
    # The lock makes two paid orders of one learner for the same course take turns.
    accounts.lock_user(db, order.user_id)
    course_ids = [line.course_id for line in order.lines]
    courses = learning.lock_courses(db, course_ids)
    if any(course.status != "published" for course in courses):
        return False
    if learning.any_owned(db, order.user_id, course_ids):
        return False
    learning.enrol(db, order.user_id, order.id, course_ids)
    for course in courses:
        course.sales += 1
    return True


def revoke(db: Session, order: Order) -> None:
    for course in learning.lock_courses(db, learning.revoke(db, order.id)):
        course.sales -= 1


def list_library(db: Session, user_id: UUID, cursor: str | None, limit: int) -> Page[LibraryItem]:
    after = decode_cursor(cursor, "library", _granted_at)
    with db.begin():
        rows = learning.library(db, user_id, after, limit)
        page, next_cursor = cut_page(
            rows, limit, lambda row: encode_cursor("library", row[1], row[0].id)
        )
        items = [
            LibraryItem(
                course_id=course.id,
                slug=course.slug,
                title=course.title,
                progress=Progress(completed_lessons=done, total_lessons=total),
                granted_at=granted_at,
            )
            for course, granted_at, done, total in page
        ]
        return Page(items=items, next_cursor=next_cursor)


def _require_owned(db: Session, user_id: UUID, course_id: UUID) -> None:
    if not learning.any_owned(db, user_id, [course_id]):
        raise Problem("not_found")


def _progress(db: Session, user_id: UUID, course_id: UUID) -> Progress:
    done, total = learning.progress(db, user_id, course_id)
    return Progress(completed_lessons=done, total_lessons=total)


def get_owned(db: Session, user_id: UUID, course_id: UUID) -> OwnedCourse:
    with db.begin():
        _require_owned(db, user_id, course_id)
        course = learning.course_with_lessons(db, course_id)
        done = learning.completed_lessons(db, user_id, course_id)
        review = learning.own_review(db, user_id, course_id)
        return OwnedCourse(
            course_id=course.id,
            title=course.title,
            lessons=[
                OwnedLesson(
                    id=lesson.id,
                    position=lesson.position,
                    title=lesson.title,
                    duration_s=lesson.duration_s,
                    body=lesson.body,
                    completed=lesson.id in done,
                )
                for lesson in course.lessons
            ],
            progress=Progress(completed_lessons=len(done), total_lessons=len(course.lessons)),
            own_review=_show_review(review, review.author.display_name) if review else None,
        )


def set_completed(
    db: Session, user_id: UUID, course_id: UUID, lesson_id: UUID, *, completed: bool
) -> Progress:
    with db.begin():
        _require_owned(db, user_id, course_id)
        if not learning.has_lesson(db, course_id, lesson_id):
            raise Problem("not_found")
        if completed:
            learning.complete(db, user_id, lesson_id)
        else:
            learning.reopen(db, user_id, lesson_id)
        return _progress(db, user_id, course_id)


def _show_review(review: models.Review, author_name: str) -> Review:
    return Review(
        id=review.id,
        author_name=author_name,
        rating=review.rating,
        body=review.body,
        created_at=review.created_at,
    )


def list_reviews(db: Session, course_id: UUID, cursor: str | None, limit: int) -> Page[Review]:
    before = decode_id_cursor(cursor)
    with db.begin():
        course = db.get(Course, course_id)
        if course is None or course.status != "published":
            raise Problem("not_found")
        rows = learning.reviews(db, course_id, before, limit)
        page, next_cursor = cut_page(rows, limit, encode_id_cursor)
        items = [_show_review(review, review.author.display_name) for review in page]
        return Page(items=items, next_cursor=next_cursor)


def create_review(db: Session, user_id: UUID, course_id: UUID, request: ReviewRequest) -> Review:
    with db.begin():
        # The lock lets reviews of one course take turns, so that each sees the ones before it.
        courses = learning.lock_courses(db, [course_id])
        if not courses or courses[0].status == "draft":
            raise Problem("not_found")
        if not learning.any_owned(db, user_id, [course_id]):
            raise Problem("forbidden", "Only learners who own this course can review it.")
        if learning.own_review(db, user_id, course_id):
            raise Problem("already_reviewed")
        author = accounts.user_by_id(db, user_id)
        review = models.Review(
            id=uuid7(),
            author=author,
            course_id=course_id,
            rating=request.rating,
            body=request.body,
            created_at=clock.now(),
        )
        db.add(review)
        db.flush()
        average, count = learning.average_rating(db, course_id)
        courses[0].rating_avg, courses[0].rating_count = average, count
        return _show_review(review, review.author.display_name)
