"""Reusable job templates."""
from alembic import op
import sqlalchemy as sa

revision = "20261223_01"
down_revision = "20260911_01"
branch_labels = None
depends_on = None


def upgrade():
    op.create_table(
        "job_templates",
        sa.Column("id", sa.String(64), primary_key=True),
        sa.Column("name", sa.String(255), nullable=False),
        sa.Column("source_job_id", sa.String(64), nullable=False),
        sa.Column("inventory", sa.String(64), nullable=False),
        sa.Column("group_name", sa.String(128), nullable=False),
        sa.Column("owner", sa.String(128), nullable=False),
        sa.Column("payload", sa.JSON(), nullable=False),
        sa.Column("created_at", sa.DateTime(timezone=True), server_default=sa.func.now(), nullable=False),
    )


def downgrade():
    op.drop_table("job_templates")
