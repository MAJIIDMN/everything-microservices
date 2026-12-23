"""Categories, courses and lessons."""

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects.postgresql import TSVECTOR

revision = "0002"
down_revision = "0001"

TIME = sa.DateTime(timezone=True)
PUBLISHED = sa.text("status = 'published'")
SEARCH = (
    "setweight(to_tsvector('english', title), 'A') || "
    "setweight(to_tsvector('english', summary), 'B')"
)
CATEGORIES = {
    "business": "Business",
    "data-science": "Data science",
    "design": "Design",
    "languages": "Languages",
    "marketing": "Marketing",
    "music": "Music",
    "photography": "Photography",
    "programming": "Programming",
}


def upgrade() -> None:
    categories = op.create_table(
        "categories",
        sa.Column("id", sa.Integer, primary_key=True),
        sa.Column("slug", sa.Text, nullable=False),
        sa.Column("name", sa.Text, nullable=False),
        sa.UniqueConstraint("slug", name="uq_categories_slug"),
    )
    op.bulk_insert(categories, [{"slug": slug, "name": name} for slug, name in CATEGORIES.items()])
    op.create_table(
        "courses",
        sa.Column("id", sa.Uuid, primary_key=True),
        sa.Column("slug", sa.Text, nullable=False),
        sa.Column("instructor_id", sa.Uuid, sa.ForeignKey("users.id"), nullable=False),
        sa.Column("category_id", sa.Integer, sa.ForeignKey("categories.id"), nullable=False),
        sa.Column("title", sa.Text, nullable=False),
        sa.Column("summary", sa.Text, nullable=False),
        sa.Column("description", sa.Text, nullable=False),
        sa.Column("level", sa.Text, nullable=False),
        sa.Column("price_minor", sa.Integer, nullable=False),
        sa.Column("currency", sa.Text, nullable=False),
        sa.Column("status", sa.Text, nullable=False),
        sa.Column("rating_avg", sa.Numeric(3, 2)),
        sa.Column("rating_count", sa.Integer, nullable=False),
        sa.Column("published_at", TIME),
        sa.Column("updated_at", TIME, nullable=False),
        sa.Column("version", sa.Integer, nullable=False),
        sa.Column("search", TSVECTOR, sa.Computed(SEARCH, persisted=True), nullable=False),
        sa.UniqueConstraint("slug", name="uq_courses_slug"),
        sa.CheckConstraint("price_minor >= 0", name="ck_courses_price"),
        sa.CheckConstraint(
            "level IN ('beginner', 'intermediate', 'advanced')", name="ck_courses_level"
        ),
        sa.CheckConstraint(
            "status IN ('draft', 'published', 'withdrawn')", name="ck_courses_status"
        ),
        sa.CheckConstraint("status = 'draft' OR published_at IS NOT NULL", name="ck_courses_date"),
    )
    op.create_index("ix_courses_instructor_id_id", "courses", ["instructor_id", "id"])
    op.create_index("ix_courses_search", "courses", ["search"], postgresql_using="gin")
    indexes: dict[str, list[str | sa.TextClause]] = {
        "ix_courses_newest": ["published_at", "id"],
        "ix_courses_category": ["category_id", "published_at", "id"],
        "ix_courses_price": ["price_minor", "id"],
        "ix_courses_rating": [sa.text("COALESCE(rating_avg, 0)"), "id"],
    }
    for name, columns in indexes.items():
        op.create_index(name, "courses", columns, postgresql_where=PUBLISHED)
    op.create_table(
        "lessons",
        sa.Column("id", sa.Uuid, primary_key=True),
        sa.Column(
            "course_id", sa.Uuid, sa.ForeignKey("courses.id", ondelete="CASCADE"), nullable=False
        ),
        sa.Column("position", sa.Integer, nullable=False),
        sa.Column("title", sa.Text, nullable=False),
        sa.Column("body", sa.Text, nullable=False),
        sa.Column("duration_s", sa.Integer, nullable=False),
        # Checked at the commit, so that lessons can swap places.
        sa.UniqueConstraint(
            "course_id",
            "position",
            name="uq_lessons_course_id_position",
            deferrable=True,
            initially="DEFERRED",
        ),
    )
