"""Count the sales of a course."""

import sqlalchemy as sa
from alembic import op

revision = "0003"
down_revision = "0002"


def upgrade() -> None:
    op.add_column(
        "courses", sa.Column("sales", sa.Integer, nullable=False, server_default=sa.text("0"))
    )
    op.alter_column("courses", "sales", server_default=None)
    op.create_check_constraint("ck_courses_sales", "courses", "sales >= 0")
