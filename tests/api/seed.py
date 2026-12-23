"""Rows that a test needs before its first request."""

from collections.abc import Sequence
from datetime import timedelta
from uuid import UUID

from fastapi import FastAPI
from sqlalchemy import select

from market import clock
from market.ids import uuid7
from market.models import Category, Course, Lesson, User


def add_instructor(app: FastAPI, name: str = "Grace") -> UUID:
    user = User(
        id=uuid7(),
        email=f"{uuid7()}@example.com",
        password_hash="-",
        display_name=name,
        role="instructor",
        created_at=clock.now(),
    )
    with app.state.sessions.begin() as db:
        db.add(user)
    return user.id


def add_course(
    app: FastAPI,
    title: str = "Python basics",
    *,
    instructor_id: UUID | None = None,
    summary: str = "A course",
    category: str = "programming",
    level: str = "beginner",
    price: int = 4900,
    rating: float | None = None,
    status: str = "published",
    age_days: float = 0,
    lessons: Sequence[str] = ("Start", "Finish"),
) -> Course:
    instructor_id = instructor_id or add_instructor(app)
    with app.state.sessions.begin() as db:
        course = Course(
            id=uuid7(),
            slug=f"{title.lower().replace(' ', '-')}-{uuid7().hex[-6:]}",
            instructor_id=instructor_id,
            category_id=db.scalars(select(Category.id).where(Category.slug == category)).one(),
            title=title,
            summary=summary,
            description="What you will learn",
            level=level,
            price_minor=price,
            currency="USD",
            status=status,
            rating_avg=rating,
            rating_count=0 if rating is None else 1,
            published_at=None if status == "draft" else clock.now() - timedelta(days=age_days),
            updated_at=clock.now(),
            lessons=[
                Lesson(id=uuid7(), position=n, title=name, body=f"Text of {name}", duration_s=60)
                for n, name in enumerate(lessons, start=1)
            ],
        )
        db.add(course)
    return course
