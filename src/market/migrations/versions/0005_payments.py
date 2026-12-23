"""Payments, events of the provider and enrolments."""

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects.postgresql import JSONB

revision = "0005"
down_revision = "0004"

TIME = sa.DateTime(timezone=True)


def upgrade() -> None:
    op.add_column("orders", sa.Column("completed_at", TIME))
    op.create_table(
        "payments",
        sa.Column("id", sa.Uuid, primary_key=True),
        sa.Column("order_id", sa.Uuid, sa.ForeignKey("orders.id"), nullable=False),
        sa.Column("amount_minor", sa.BigInteger, nullable=False),
        sa.Column("currency", sa.Text, nullable=False),
        sa.Column("status", sa.Text, nullable=False),
        sa.Column("provider_ref", sa.Text),
        sa.Column("failure_code", sa.Text),
        sa.Column("refund_requested_at", TIME),
        sa.Column("next_check_at", TIME, nullable=False),
        sa.Column("created_at", TIME, nullable=False),
        sa.Column("updated_at", TIME, nullable=False),
        sa.UniqueConstraint("provider_ref", name="uq_payments_provider_ref"),
        sa.CheckConstraint(
            "status IN ('processing', 'captured', 'failed', 'refunded')", name="ck_payments_status"
        ),
        sa.CheckConstraint("amount_minor > 0", name="ck_payments_amount"),
    )
    op.create_index("ix_payments_order_id", "payments", ["order_id"])
    op.create_index(
        "uq_payments_active",
        "payments",
        ["order_id"],
        unique=True,
        postgresql_where=sa.text("status IN ('processing', 'captured')"),
    )
    op.create_index(
        "ix_payments_unsettled",
        "payments",
        ["next_check_at"],
        postgresql_where=sa.text(
            "status = 'processing' OR (refund_requested_at IS NOT NULL AND status <> 'refunded')"
        ),
    )
    op.create_table(
        "provider_events",
        sa.Column("provider_event_id", sa.Text, primary_key=True),
        sa.Column("type", sa.Text, nullable=False),
        sa.Column("charge_id", sa.Text, nullable=False),
        sa.Column("payload", JSONB, nullable=False),
        sa.Column("received_at", TIME, nullable=False),
    )
    op.create_index("ix_provider_events_charge_id", "provider_events", ["charge_id"])
    op.create_table(
        "enrolments",
        sa.Column("user_id", sa.Uuid, sa.ForeignKey("users.id"), primary_key=True),
        sa.Column("course_id", sa.Uuid, sa.ForeignKey("courses.id"), primary_key=True),
        sa.Column("order_id", sa.Uuid, sa.ForeignKey("orders.id"), nullable=False),
        sa.Column("status", sa.Text, nullable=False),
        sa.Column("granted_at", TIME, nullable=False),
        sa.CheckConstraint("status IN ('active', 'revoked')", name="ck_enrolments_status"),
    )
    op.create_index("ix_enrolments_order_id", "enrolments", ["order_id"])
    op.create_index(
        "ix_enrolments_library", "enrolments", ["user_id", "status", "granted_at", "course_id"]
    )
