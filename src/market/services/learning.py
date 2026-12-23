from sqlalchemy.orm import Session

from market.models import Order
from market.repositories import accounts, learning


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
