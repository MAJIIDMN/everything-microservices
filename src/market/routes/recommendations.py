from typing import Annotated
from uuid import UUID

from fastapi import APIRouter, Query
from pydantic.json_schema import SkipJsonSchema

from market.db import Db
from market.openapi import responses
from market.routes.auth import OptionalUser
from market.schemas import Recommendations
from market.services import recommendations

router = APIRouter(prefix="/v1", tags=["recommendations"])


@router.get(
    "/recommendations",
    operation_id="getRecommendations",
    summary="Courses for a user or next to a course",
    description="Works without a token. With one, courses the user owns are left out.",
    responses=responses(200, 422, 503),
)
def get_recommendations(
    caller: OptionalUser,
    db: Db,
    course_id: Annotated[
        UUID | SkipJsonSchema[None], Query(description="Leave out for the home page")
    ] = None,
    limit: Annotated[int, Query(ge=1, le=12)] = 6,
) -> Recommendations:
    user_id = caller.user_id if caller else None
    return recommendations.recommend(db, user_id, course_id, limit)
