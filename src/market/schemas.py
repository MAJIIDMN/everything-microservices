"""Request and response bodies. Names and limits follow contracts/openapi.yaml."""

from datetime import datetime
from typing import Annotated, Literal
from uuid import UUID

from pydantic import AfterValidator, BaseModel, ConfigDict, EmailStr, Field


def _without_nul(value: str) -> str:
    if "\0" in value:
        raise ValueError("PostgreSQL cannot store NUL characters")
    return value


Text = Annotated[str, AfterValidator(_without_nul)]
NotNegative = Annotated[int, Field(ge=0)]
Email = Annotated[EmailStr, AfterValidator(str.lower)]
Level = Literal["beginner", "intermediate", "advanced"]
Role = Literal["learner", "instructor"]


class RequestBody(BaseModel):
    """Refuses unknown fields and does not turn "5" into 5."""

    model_config = ConfigDict(extra="forbid", strict=True)


class ResponseBody(BaseModel):
    model_config = ConfigDict(from_attributes=True)


class Status(ResponseBody):
    status: Literal["ok"]


class FieldError(ResponseBody):
    field: str
    code: str


class Problem(ResponseBody):
    type: str
    title: str
    status: int
    code: str
    detail: str = Field(default_factory=str)
    request_id: str
    errors: list[FieldError] = Field(default_factory=list)


class User(ResponseBody):
    id: UUID
    email: EmailStr
    display_name: str
    role: Role


class Session(ResponseBody):
    access_token: str
    expires_in: int = Field(description="Seconds")
    user: User


class RegisterRequest(RequestBody):
    email: Email = Field(max_length=254)
    password: str = Field(min_length=12, max_length=128)
    display_name: Text = Field(min_length=1, max_length=80)
    role: Role


class LoginRequest(RequestBody):
    email: Email = Field(max_length=254)
    password: str = Field(min_length=1, max_length=128)


class Page[Item](ResponseBody):
    items: list[Item]
    next_cursor: str | None


class Money(ResponseBody):
    amount_minor: NotNegative
    currency: str = Field(pattern="^[A-Z]{3}$")


class Rating(ResponseBody):
    average: Annotated[float, Field(ge=1, le=5)] | None
    count: NotNegative


class Category(ResponseBody):
    slug: str
    name: str


class Categories(ResponseBody):
    items: list[Category]


class CourseCard(ResponseBody):
    id: UUID
    slug: str
    title: str
    summary: str
    category: str
    level: Level
    price: Money
    rating: Rating
    instructor_name: str


class LessonOutline(ResponseBody):
    id: UUID
    position: int
    title: str
    duration_s: int


class Course(CourseCard):
    description: str = Field(description="Markdown without HTML")
    lessons: list[LessonOutline]
    published_at: datetime
