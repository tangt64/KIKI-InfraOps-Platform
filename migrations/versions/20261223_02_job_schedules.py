"""Scheduled template launches."""
from alembic import op
import sqlalchemy as sa

revision = "20261223_02"
down_revision = "20261223_01"
branch_labels = None
depends_on = None


def upgrade():
    op.create_table(
        "job_schedules",
        sa.Column("id", sa.String(64), primary_key=True),
        sa.Column("template_id", sa.String(64), sa.ForeignKey("job_templates.id", ondelete="CASCADE"), nullable=False),
        sa.Column("owner", sa.String(128), nullable=False),
        sa.Column("next_run", sa.DateTime(timezone=True), nullable=False),
        sa.Column("interval_seconds", sa.Integer(), nullable=False),
        sa.Column("enabled", sa.Boolean(), nullable=False),
        sa.Column("last_job_id", sa.String(64), nullable=False, server_default=""),
        sa.Column("last_error", sa.Text(), nullable=False, server_default=""),
    )
    op.create_index("ix_job_schedules_due", "job_schedules", ["enabled", "next_run"])


def downgrade():
    op.drop_table("job_schedules")
