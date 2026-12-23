from uuid import UUID

from sqlalchemy.orm import Session

from market.repositories import recommendations
from market.schemas import Recommendations
from market.services.catalog import card


def recommend(
    db: Session, user_id: UUID | None, course_id: UUID | None, limit: int
) -> Recommendations:
    """Next to a course: what was bought with it. At home: what goes with the own courses."""
    with db.begin():
        owned = recommendations.owned_courses(db, user_id) if user_id else set()
        start = {course_id} if course_id else owned
        hidden = owned | start
        together = recommendations.bought_together(db, start, hidden, limit) if start else []
        if together:
            return Recommendations(strategy="bought_together", items=[card(x) for x in together])
        popular = recommendations.popular(db, hidden, limit)
        return Recommendations(strategy="popular", items=[card(x) for x in popular])
