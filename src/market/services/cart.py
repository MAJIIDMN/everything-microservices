from uuid import UUID

from sqlalchemy.orm import Session

from market.errors import Problem
from market.models import CURRENCY, Course
from market.repositories import learning, orders
from market.schemas import Cart, CartItem, Money
from market.services.catalog import card


def _show(db: Session, user_id: UUID) -> Cart:
    courses = orders.cart_courses(db, user_id)
    items = [CartItem(course=card(x), available=x.status == "published") for x in courses]
    total = sum(item.course.price.amount_minor for item in items if item.available)
    return Cart(items=items, total=Money(amount_minor=total, currency=CURRENCY))


def get(db: Session, user_id: UUID) -> Cart:
    with db.begin():
        return _show(db, user_id)


def add(db: Session, user_id: UUID, course_id: UUID) -> Cart:
    with db.begin():
        course = db.get(Course, course_id)
        if course is None or course.status == "draft":
            raise Problem("not_found")
        if course.status == "withdrawn":
            raise Problem("course_unavailable")
        if learning.any_owned(db, user_id, [course_id]):
            raise Problem("already_enrolled")
        orders.add_to_cart(db, user_id, course_id)
        return _show(db, user_id)


def remove(db: Session, user_id: UUID, course_id: UUID) -> Cart:
    with db.begin():
        orders.remove_from_cart(db, user_id, [course_id])
        return _show(db, user_id)
