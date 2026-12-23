"""Tables. The migrations in market/migrations build them, a test compares both."""

from datetime import datetime
from decimal import Decimal
from uuid import UUID

from sqlalchemy import (
    BigInteger,
    CheckConstraint,
    Computed,
    DateTime,
    ForeignKey,
    Index,
    MetaData,
    Numeric,
    Text,
    UniqueConstraint,
    func,
    text,
)
from sqlalchemy.dialects.postgresql import TSVECTOR
from sqlalchemy.orm import DeclarativeBase, Mapped, deferred, mapped_column, relationship

from market.ids import uuid7

# The only currency on sale. Amounts carry it, so that a second one needs no migration.
CURRENCY = "USD"
PUBLISHED = "status = 'published'"


class Base(DeclarativeBase):
    metadata = MetaData(
        naming_convention={
            "ix": "ix_%(table_name)s_%(column_0_N_name)s",
            "uq": "uq_%(table_name)s_%(column_0_N_name)s",
            "ck": "ck_%(table_name)s_%(constraint_name)s",
        }
    )
    type_annotation_map = {datetime: DateTime(timezone=True), str: Text}  # noqa: RUF012


class User(Base):
    __tablename__ = "users"
    __table_args__ = (
        CheckConstraint("email = lower(email)", name="email_lower"),
        CheckConstraint("role IN ('learner', 'instructor')", name="role"),
    )

    id: Mapped[UUID] = mapped_column(primary_key=True, default=uuid7)
    email: Mapped[str] = mapped_column(unique=True)
    password_hash: Mapped[str]
    display_name: Mapped[str]
    role: Mapped[str]
    created_at: Mapped[datetime]


class RefreshToken(Base):
    """One link in a chain of rotated tokens. `used_at` is also set when it is revoked."""

    __tablename__ = "refresh_tokens"

    id: Mapped[UUID] = mapped_column(primary_key=True, default=uuid7)
    user_id: Mapped[UUID] = mapped_column(ForeignKey("users.id"), index=True)
    family_id: Mapped[UUID] = mapped_column(index=True)
    token_hash: Mapped[bytes] = mapped_column(unique=True)
    expires_at: Mapped[datetime]
    used_at: Mapped[datetime | None]


class RateLimitHit(Base):
    __tablename__ = "rate_limit_hits"
    __table_args__ = (Index(None, "key", "at"),)

    id: Mapped[UUID] = mapped_column(primary_key=True, default=uuid7)
    key: Mapped[bytes]
    at: Mapped[datetime]


class Category(Base):
    __tablename__ = "categories"

    id: Mapped[int] = mapped_column(primary_key=True)
    slug: Mapped[str] = mapped_column(unique=True)
    name: Mapped[str]


class Lesson(Base):
    __tablename__ = "lessons"
    __table_args__ = (
        UniqueConstraint("course_id", "position", deferrable=True, initially="DEFERRED"),
    )

    id: Mapped[UUID] = mapped_column(primary_key=True, default=uuid7)
    course_id: Mapped[UUID] = mapped_column(ForeignKey("courses.id", ondelete="CASCADE"))
    position: Mapped[int]
    title: Mapped[str]
    body: Mapped[str] = mapped_column(deferred=True, deferred_raiseload=True)
    duration_s: Mapped[int]


class Course(Base):
    __tablename__ = "courses"

    id: Mapped[UUID] = mapped_column(primary_key=True, default=uuid7)
    slug: Mapped[str] = mapped_column(unique=True)
    instructor_id: Mapped[UUID] = mapped_column(ForeignKey("users.id"))
    category_id: Mapped[int] = mapped_column(ForeignKey("categories.id"))
    title: Mapped[str]
    summary: Mapped[str]
    description: Mapped[str]
    level: Mapped[str]
    price_minor: Mapped[int]
    currency: Mapped[str]
    status: Mapped[str]
    rating_avg: Mapped[Decimal | None] = mapped_column(Numeric(3, 2))
    rating_count: Mapped[int] = mapped_column(default=0)
    sales: Mapped[int] = mapped_column(default=0)
    published_at: Mapped[datetime | None]
    updated_at: Mapped[datetime]
    version: Mapped[int] = mapped_column(default=1)
    search: Mapped[str] = deferred(
        mapped_column(
            TSVECTOR,
            Computed(
                "setweight(to_tsvector('english', title), 'A') || "
                "setweight(to_tsvector('english', summary), 'B')",
                persisted=True,
            ),
        ),
        raiseload=True,
    )

    # Loading one of these by accident is an error, queries ask for them.
    category: Mapped[Category] = relationship(lazy="raise")
    instructor: Mapped[User] = relationship(lazy="raise")
    lessons: Mapped[list[Lesson]] = relationship(
        lazy="raise", order_by=Lesson.position, cascade="all, delete-orphan"
    )

    __table_args__ = (
        CheckConstraint("price_minor >= 0", name="price"),
        CheckConstraint("sales >= 0", name="sales"),
        CheckConstraint("level IN ('beginner', 'intermediate', 'advanced')", name="level"),
        CheckConstraint("status IN ('draft', 'published', 'withdrawn')", name="status"),
        CheckConstraint("status = 'draft' OR published_at IS NOT NULL", name="date"),
        Index(None, "instructor_id", "id"),
        Index(None, "search", postgresql_using="gin"),
        Index("ix_courses_newest", "published_at", "id", postgresql_where=text(PUBLISHED)),
        Index(
            "ix_courses_category",
            "category_id",
            "published_at",
            "id",
            postgresql_where=text(PUBLISHED),
        ),
        Index("ix_courses_price", "price_minor", "id", postgresql_where=text(PUBLISHED)),
        Index(
            "ix_courses_rating",
            func.coalesce(rating_avg, text("0")),
            "id",
            postgresql_where=text(PUBLISHED),
        ),
    )


class CartItem(Base):
    __tablename__ = "cart_items"

    user_id: Mapped[UUID] = mapped_column(ForeignKey("users.id"), primary_key=True)
    course_id: Mapped[UUID] = mapped_column(ForeignKey("courses.id"), primary_key=True)
    added_at: Mapped[datetime]


class OrderLine(Base):
    """Title and price are copies: an order does not change with the course."""

    __tablename__ = "order_lines"

    order_id: Mapped[UUID] = mapped_column(ForeignKey("orders.id"), primary_key=True)
    course_id: Mapped[UUID] = mapped_column(ForeignKey("courses.id"), primary_key=True, index=True)
    title: Mapped[str]
    price_minor: Mapped[int]


class Order(Base):
    __tablename__ = "orders"
    __table_args__ = (
        UniqueConstraint("user_id", "idempotency_key"),
        CheckConstraint(
            "status IN ('pending_payment', 'paid', 'completed', 'cancelled', "
            "'refund_pending', 'refunded')",
            name="status",
        ),
        CheckConstraint("total_minor > 0", name="total"),
        Index(None, "user_id", "id"),
        Index(
            "ix_orders_unpaid", "expires_at", postgresql_where=text("status = 'pending_payment'")
        ),
    )

    id: Mapped[UUID] = mapped_column(primary_key=True, default=uuid7)
    user_id: Mapped[UUID] = mapped_column(ForeignKey("users.id"))
    status: Mapped[str]
    total_minor: Mapped[int] = mapped_column(BigInteger)
    currency: Mapped[str]
    idempotency_key: Mapped[UUID]
    request_hash: Mapped[bytes]
    created_at: Mapped[datetime]
    expires_at: Mapped[datetime]

    lines: Mapped[list[OrderLine]] = relationship(lazy="raise", order_by=OrderLine.course_id)
