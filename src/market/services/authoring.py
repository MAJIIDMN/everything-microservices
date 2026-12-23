import re
import secrets
import unicodedata
from uuid import UUID

from sqlalchemy.orm import Session

from market import clock
from market.errors import Problem
from market.ids import uuid7
from market.models import CURRENCY, Category, Course, Lesson
from market.pagination import cut_page, decode_id_cursor, encode_id_cursor
from market.repositories import authoring
from market.schemas import CourseInput, CourseUpdate, InstructorCourse, LessonInput, Money, Page


def _slug(title: str) -> str:
    ascii_title = unicodedata.normalize("NFKD", title).encode("ascii", "ignore").decode()
    words = re.sub(r"[^a-z0-9]+", "-", ascii_title.lower()).strip("-")
    return f"{words or 'course'}-{secrets.token_hex(4)}"


def _show(course: Course) -> InstructorCourse:
    return InstructorCourse(
        id=course.id,
        slug=course.slug,
        status=course.status,
        version=course.version,
        title=course.title,
        summary=course.summary,
        description=course.description,
        category=course.category.slug,
        level=course.level,
        lessons=[
            LessonInput(id=x.id, title=x.title, body=x.body, duration_s=x.duration_s)
            for x in course.lessons
        ],
        price=Money(amount_minor=course.price_minor, currency=course.currency),
        sales=course.sales,
        updated_at=course.updated_at,
    )


def _category(db: Session, slug: str) -> Category:
    category = authoring.category_by_slug(db, slug)
    if category is None:
        raise Problem("validation_failed", errors=[("category", "unknown")])
    return category


def _lessons(sent: list[LessonInput], existing: list[Lesson]) -> list[Lesson]:
    """The sent lessons in their order. One with an id keeps its row and so its progress."""
    left = {lesson.id: lesson for lesson in existing}
    known = set(left)
    lessons = []
    for index, item in enumerate(sent):
        if "id" in item.model_fields_set:
            lesson = left.pop(item.id, None)
            if lesson is None:
                code = "repeated" if item.id in known else "unknown"
                raise Problem("validation_failed", errors=[(f"lessons.{index}.id", code)])
        else:
            lesson = Lesson(id=uuid7())
        lesson.position = index + 1
        lesson.title, lesson.body, lesson.duration_s = item.title, item.body, item.duration_s
        lessons.append(lesson)
    return lessons


def _require_complete(course: Course) -> None:
    missing = []
    if not course.lessons:
        missing.append(("lessons", "required"))
    if course.price_minor == 0:
        missing.append(("price_minor", "required"))
    if missing:
        raise Problem("course_not_publishable", errors=missing)


def _lock_own(db: Session, instructor_id: UUID, course_id: UUID) -> Course:
    course = authoring.own_course(db, instructor_id, course_id, lock=True)
    if course is None:
        raise Problem("not_found")
    return course


def _touch(course: Course) -> None:
    course.version += 1
    course.updated_at = clock.now()


def list_own(
    db: Session, instructor_id: UUID, cursor: str | None, limit: int
) -> Page[InstructorCourse]:
    before = decode_id_cursor(cursor)
    with db.begin():
        rows = authoring.own_courses(db, instructor_id, before, limit)
        page, next_cursor = cut_page(rows, limit, encode_id_cursor)
        return Page(items=[_show(course) for course in page], next_cursor=next_cursor)


def get_own(db: Session, instructor_id: UUID, course_id: UUID) -> InstructorCourse:
    with db.begin():
        course = authoring.own_course(db, instructor_id, course_id)
        if course is None:
            raise Problem("not_found")
        return _show(course)


def create(db: Session, instructor_id: UUID, content: CourseInput) -> InstructorCourse:
    with db.begin():
        course = Course(
            id=uuid7(),
            slug=_slug(content.title),
            instructor_id=instructor_id,
            category=_category(db, content.category),
            title=content.title,
            summary=content.summary,
            description=content.description,
            level=content.level,
            price_minor=content.price_minor,
            currency=CURRENCY,
            status="draft",
            updated_at=clock.now(),
            lessons=_lessons(content.lessons, []),
        )
        db.add(course)
        db.flush()
        return _show(course)


def update(
    db: Session, instructor_id: UUID, course_id: UUID, content: CourseUpdate
) -> InstructorCourse:
    with db.begin():
        course = _lock_own(db, instructor_id, course_id)
        if course.version != content.version:
            raise Problem("version_conflict")
        course.category = _category(db, content.category)
        course.title = content.title
        course.summary = content.summary
        course.description = content.description
        course.level = content.level
        course.price_minor = content.price_minor
        course.lessons = _lessons(content.lessons, course.lessons)
        if course.status != "draft":
            _require_complete(course)
        _touch(course)
        return _show(course)


def publish(db: Session, instructor_id: UUID, course_id: UUID) -> InstructorCourse:
    with db.begin():
        course = _lock_own(db, instructor_id, course_id)
        if course.status == "withdrawn":
            raise Problem("course_not_publishable", "A withdrawn course cannot come back.")
        if course.status == "draft":
            _require_complete(course)
            course.status = "published"
            course.published_at = clock.now()
            _touch(course)
        return _show(course)


def withdraw(db: Session, instructor_id: UUID, course_id: UUID) -> InstructorCourse:
    with db.begin():
        course = _lock_own(db, instructor_id, course_id)
        if course.status == "draft":
            raise Problem("course_not_published")
        if course.status == "published":
            course.status = "withdrawn"
            _touch(course)
        return _show(course)
