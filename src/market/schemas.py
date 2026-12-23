"""Request and response bodies. Names and limits follow contracts/openapi.yaml."""

from datetime import datetime
from typing import Annotated, Literal
from uuid import UUID

from pydantic import AfterValidator, BaseModel, ConfigDict, EmailStr, Field
from pydantic_core import PydanticCustomError


def _without_nul(value: str) -> str:
    if "\0" in value:
        raise ValueError("PostgreSQL cannot store NUL characters")
    return value


def _fits_the_column(value: int) -> int:
    if value >= 2**31:
        raise PydanticCustomError("less_than_equal", "Must be less than 2147483648")
    return value


Text = Annotated[str, AfterValidator(_without_nul)]
Stars = Annotated[int, Field(ge=1, le=5)]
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
    model_config = ConfigDict(strict=True)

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


class LessonInput(RequestBody):
    # Null is refused: the default is not validated, a sent value is.
    id: UUID = Field(  # type: ignore[assignment]
        default=None, strict=False, description="Leave out for a new lesson"
    )
    title: Text = Field(min_length=1, max_length=120)
    body: Text = Field(min_length=1, max_length=50_000)
    duration_s: Annotated[NotNegative, AfterValidator(_fits_the_column)]


class _CourseContent(BaseModel):
    title: Text = Field(min_length=1, max_length=120)
    summary: Text = Field(min_length=1, max_length=300)
    description: Text = Field(min_length=1, max_length=20_000)
    category: Text
    level: Level
    lessons: list[LessonInput] = Field(max_length=100)


class CourseInput(_CourseContent, RequestBody):
    price_minor: int = Field(ge=0, le=100_000)


class CourseUpdate(CourseInput):
    version: int = Field(description="Version that was read")


class InstructorCourse(_CourseContent, ResponseBody):
    id: UUID
    slug: str
    status: Literal["draft", "published", "withdrawn"]
    version: int
    price: Money
    sales: int
    updated_at: datetime


class CartItem(ResponseBody):
    course: CourseCard
    available: bool


class Cart(ResponseBody):
    items: list[CartItem]
    total: Money


class CreateOrderRequest(RequestBody):
    expected_total: Money


class OrderLine(ResponseBody):
    course_id: UUID
    title: str
    price: Money


class Payment(ResponseBody):
    id: UUID
    status: Literal["processing", "captured", "failed", "refunded"]
    failure_code: str | None


class Order(ResponseBody):
    id: UUID
    status: Literal[
        "pending_payment", "paid", "completed", "cancelled", "refund_pending", "refunded"
    ]
    lines: list[OrderLine]
    total: Money
    payment: Payment | None
    created_at: datetime
    expires_at: datetime | None
    refundable_until: datetime | None


class PayRequest(RequestBody):
    payment_token: str = Field(description="tok_ok, tok_declined, tok_slow or tok_lost_webhook")


# Unknown fields are ignored: the provider may add some at any time.
class ProviderEvent(BaseModel):
    id: Text
    type: Literal["charge.captured", "charge.failed", "charge.refunded"]
    charge_id: Text
    failure_code: Text | None = None
    created_at: datetime


class RefundRequest(RequestBody):
    reason: Text = Field(min_length=1, max_length=500)


class Progress(ResponseBody):
    completed_lessons: int
    total_lessons: int


class LibraryItem(ResponseBody):
    course_id: UUID
    slug: str
    title: str
    progress: Progress
    granted_at: datetime


class ReviewRequest(RequestBody):
    rating: Stars
    body: Text = Field(min_length=1, max_length=2000)


class Review(ResponseBody):
    id: UUID
    author_name: str
    rating: Stars
    body: str
    created_at: datetime


class OwnedLesson(LessonOutline):
    body: str = Field(description="Markdown without HTML")
    completed: bool


class OwnedCourse(ResponseBody):
    course_id: UUID
    title: str
    lessons: list[OwnedLesson]
    progress: Progress
    own_review: Review | None


class Recommendations(ResponseBody):
    strategy: Literal["bought_together", "popular"]
    items: list[CourseCard]
