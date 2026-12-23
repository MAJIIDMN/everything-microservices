"""Indexes for "bought together" and for the best sellers."""

import sqlalchemy as sa
from alembic import op

revision = "0008"
down_revision = "0007"


def upgrade() -> None:
    op.drop_index("ix_order_lines_course_id", "order_lines")
    op.create_index("ix_order_lines_course_id_order_id", "order_lines", ["course_id", "order_id"])
    op.create_index(
        "ix_courses_popular",
        "courses",
        ["sales", "published_at", "id"],
        postgresql_where=sa.text("status = 'published'"),
    )
