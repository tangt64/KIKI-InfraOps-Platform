"""Opt-in monitoring agent tables; no schedules are enabled by migration."""
from alembic import op
import sqlalchemy as sa

revision = "20260911_01"
down_revision = "20260719_01"
branch_labels = None
depends_on = None


def upgrade():
    existing = sa.inspect(op.get_bind()).get_table_names()
    if "monitor_targets" in existing and "monitor_runs" in existing:
        return  # Development create_all databases already have both tables.
    op.create_table("monitor_targets",
        sa.Column("node_id", sa.String(255), primary_key=True),
        sa.Column("enabled", sa.Boolean(), nullable=False),
        sa.Column("requested", sa.Boolean(), nullable=False),
        sa.Column("interval", sa.Integer(), nullable=False),
        sa.Column("objective", sa.Text(), nullable=False),
        sa.Column("actor", sa.String(128), nullable=False),
        sa.Column("next_due", sa.Float(), nullable=False),
        sa.Column("lease_until", sa.Float(), nullable=False),
        sa.Column("token", sa.String(64), nullable=False),
        sa.Column("phase", sa.String(32), nullable=False),
        sa.Column("latest", sa.JSON(), nullable=False))
    op.create_table("monitor_runs",
        sa.Column("id", sa.String(64), primary_key=True),
        sa.Column("node_id", sa.String(255), nullable=False),
        sa.Column("started", sa.Float(), nullable=False),
        sa.Column("finished", sa.Float(), nullable=False),
        sa.Column("actor", sa.String(128), nullable=False),
        sa.Column("result", sa.JSON(), nullable=False))
    op.create_index("ix_monitor_runs_node_id", "monitor_runs", ["node_id"])
    op.create_index("ix_monitor_runs_started", "monitor_runs", ["started"])


def downgrade():
    op.drop_table("monitor_runs")
    op.drop_table("monitor_targets")
