"""Operational observability baseline.

Revision ID: 20260719_01
Revises:
Create Date: 2026-07-19

This baseline is intentionally upgrade-safe for databases previously created
with SQLAlchemy create_all(). Its downgrade is non-destructive.
"""
from __future__ import annotations

from alembic import op
import sqlalchemy as sa

revision = "20260719_01"
down_revision = None
branch_labels = None
depends_on = None


def _columns(table_name: str) -> set[str]:
    inspector = sa.inspect(op.get_bind())
    if table_name not in inspector.get_table_names():
        return set()
    return {column["name"] for column in inspector.get_columns(table_name)}


def _table_exists(table_name: str) -> bool:
    return table_name in sa.inspect(op.get_bind()).get_table_names()


def _ensure_index(name: str, table: str, columns: list[str], unique: bool = False) -> None:
    indexes = {item["name"] for item in sa.inspect(op.get_bind()).get_indexes(table)}
    if name not in indexes:
        op.create_index(name, table, columns, unique=unique)


def _create_baseline_tables() -> None:
    timestamp = sa.text("CURRENT_TIMESTAMP")
    if not _table_exists("jobs"):
        op.create_table(
            "jobs",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("job_id", sa.String(64), nullable=False),
            sa.Column("title", sa.String(255), nullable=False),
            sa.Column("prompt", sa.Text(), nullable=False),
            sa.Column("inventory", sa.String(64), nullable=False),
            sa.Column("group_name", sa.String(128), nullable=False),
            sa.Column("constraints", sa.Text(), nullable=False, server_default=""),
            sa.Column("status", sa.String(32), nullable=False, server_default="created"),
            sa.Column("summary", sa.Text(), nullable=False, server_default=""),
            sa.Column("generated_yaml", sa.Text(), nullable=False, server_default=""),
            sa.Column("validation_summary", sa.Text(), nullable=False, server_default=""),
            sa.Column("dryrun_summary", sa.Text(), nullable=False, server_default=""),
            sa.Column("run_summary", sa.Text(), nullable=False, server_default=""),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
            sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
        )

    if not _table_exists("activity_logs"):
        op.create_table(
            "activity_logs",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("username", sa.String(128), nullable=False, server_default=""),
            sa.Column("user_token_hint", sa.String(32), nullable=False, server_default=""),
            sa.Column("source", sa.String(64), nullable=False, server_default="web"),
            sa.Column("action", sa.String(96), nullable=False),
            sa.Column("target", sa.String(128), nullable=False, server_default=""),
            sa.Column("prompt", sa.Text(), nullable=False, server_default=""),
            sa.Column("job_id", sa.String(64), nullable=False, server_default=""),
            sa.Column("status", sa.String(32), nullable=False, server_default="started"),
            sa.Column("detail", sa.Text(), nullable=False, server_default=""),
            sa.Column("transcript_path", sa.Text(), nullable=False, server_default=""),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
            sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
        )

    if not _table_exists("nodes"):
        op.create_table(
            "nodes",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("node_id", sa.String(255), nullable=False),
            sa.Column("inventory", sa.String(64), nullable=False),
            sa.Column("hostname", sa.String(255), nullable=False),
            sa.Column("address", sa.String(512), nullable=False, server_default=""),
            sa.Column("groups", sa.JSON(), nullable=False, server_default="[]"),
            sa.Column("enabled", sa.Boolean(), nullable=False, server_default=sa.true()),
            sa.Column("health_status", sa.String(32), nullable=False, server_default="unknown"),
            sa.Column("last_seen_at", sa.DateTime(timezone=True)),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
            sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
            sa.UniqueConstraint("inventory", "hostname", name="uq_nodes_inventory_hostname"),
        )

    if not _table_exists("node_snapshots"):
        op.create_table(
            "node_snapshots",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("node_id", sa.String(255), nullable=False),
            sa.Column("collection_id", sa.String(64), nullable=False),
            sa.Column("collected_at", sa.DateTime(timezone=True), nullable=False),
            sa.Column("cpu_load_1m", sa.Float()),
            sa.Column("cpu_vcpus", sa.Integer()),
            sa.Column("memory_used_percent", sa.Float()),
            sa.Column("disk_max_used_percent", sa.Float()),
            sa.Column("failed_service_count", sa.Integer(), nullable=False, server_default="0"),
            sa.Column("critical_log_count", sa.Integer(), nullable=False, server_default="0"),
            sa.Column("health_status", sa.String(32), nullable=False, server_default="unknown"),
            sa.Column("health_reason", sa.Text(), nullable=False, server_default=""),
            sa.Column("source_status", sa.JSON(), nullable=False, server_default="{}"),
            sa.Column("payload", sa.JSON(), nullable=False, server_default="{}"),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
        )

    if not _table_exists("collection_runs"):
        op.create_table(
            "collection_runs",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("collection_id", sa.String(64), nullable=False),
            sa.Column("kind", sa.String(32), nullable=False, server_default="status"),
            sa.Column("inventory", sa.String(64), nullable=False),
            sa.Column("group_name", sa.String(128), nullable=False, server_default="all"),
            sa.Column("status", sa.String(32), nullable=False, server_default="started"),
            sa.Column("node_count", sa.Integer(), nullable=False, server_default="0"),
            sa.Column("summary", sa.Text(), nullable=False, server_default=""),
            sa.Column("artifact_dir", sa.Text(), nullable=False, server_default=""),
            sa.Column("started_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
            sa.Column("finished_at", sa.DateTime(timezone=True)),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
        )

    if not _table_exists("analysis_runs"):
        op.create_table(
            "analysis_runs",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("analysis_id", sa.String(64), nullable=False),
            sa.Column("node_id", sa.String(255), nullable=False),
            sa.Column("snapshot_id", sa.Integer()),
            sa.Column("model", sa.String(255), nullable=False, server_default=""),
            sa.Column("status", sa.String(32), nullable=False, server_default="completed"),
            sa.Column("summary", sa.Text(), nullable=False, server_default=""),
            sa.Column("evidence", sa.JSON(), nullable=False, server_default="{}"),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
        )

    if not _table_exists("worker_heartbeats"):
        op.create_table(
            "worker_heartbeats",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("worker_name", sa.String(128), nullable=False),
            sa.Column("status", sa.String(32), nullable=False, server_default="starting"),
            sa.Column("detail", sa.JSON(), nullable=False, server_default="{}"),
            sa.Column("last_seen_at", sa.DateTime(timezone=True), nullable=False),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
            sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
        )

    if not _table_exists("platform_user_roles"):
        op.create_table(
            "platform_user_roles",
            sa.Column("id", sa.Integer(), primary_key=True),
            sa.Column("username", sa.String(128), nullable=False),
            sa.Column("role", sa.String(32), nullable=False, server_default="viewer"),
            sa.Column("created_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
            sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False, server_default=timestamp),
        )

    for name, table, columns, unique in (
        ("ix_jobs_id", "jobs", ["id"], False),
        ("ix_jobs_job_id", "jobs", ["job_id"], True),
        ("ix_jobs_status", "jobs", ["status"], False),
        ("ix_jobs_inventory", "jobs", ["inventory"], False),
        ("ix_jobs_group_name", "jobs", ["group_name"], False),
        ("ix_activity_logs_id", "activity_logs", ["id"], False),
        ("ix_activity_logs_username", "activity_logs", ["username"], False),
        ("ix_activity_logs_user_token_hint", "activity_logs", ["user_token_hint"], False),
        ("ix_activity_logs_source", "activity_logs", ["source"], False),
        ("ix_activity_logs_action", "activity_logs", ["action"], False),
        ("ix_activity_logs_target", "activity_logs", ["target"], False),
        ("ix_activity_logs_job_id", "activity_logs", ["job_id"], False),
        ("ix_activity_logs_status", "activity_logs", ["status"], False),
        ("ix_activity_logs_created_at", "activity_logs", ["created_at"], False),
        ("ix_nodes_node_id", "nodes", ["node_id"], True),
        ("ix_nodes_health_status", "nodes", ["health_status"], False),
        ("ix_nodes_inventory", "nodes", ["inventory"], False),
        ("ix_nodes_hostname", "nodes", ["hostname"], False),
        ("ix_nodes_enabled", "nodes", ["enabled"], False),
        ("ix_nodes_last_seen_at", "nodes", ["last_seen_at"], False),
        ("ix_node_snapshots_node_id", "node_snapshots", ["node_id"], False),
        ("ix_node_snapshots_collection_id", "node_snapshots", ["collection_id"], False),
        ("ix_node_snapshots_collected_at", "node_snapshots", ["collected_at"], False),
        ("ix_node_snapshots_health_status", "node_snapshots", ["health_status"], False),
        ("ix_collection_runs_collection_id", "collection_runs", ["collection_id"], True),
        ("ix_collection_runs_kind", "collection_runs", ["kind"], False),
        ("ix_collection_runs_inventory", "collection_runs", ["inventory"], False),
        ("ix_collection_runs_status", "collection_runs", ["status"], False),
        ("ix_collection_runs_created_at", "collection_runs", ["created_at"], False),
        ("ix_analysis_runs_analysis_id", "analysis_runs", ["analysis_id"], True),
        ("ix_analysis_runs_node_id", "analysis_runs", ["node_id"], False),
        ("ix_analysis_runs_snapshot_id", "analysis_runs", ["snapshot_id"], False),
        ("ix_analysis_runs_status", "analysis_runs", ["status"], False),
        ("ix_analysis_runs_created_at", "analysis_runs", ["created_at"], False),
        ("ix_worker_heartbeats_worker_name", "worker_heartbeats", ["worker_name"], True),
        ("ix_worker_heartbeats_status", "worker_heartbeats", ["status"], False),
        ("ix_worker_heartbeats_last_seen_at", "worker_heartbeats", ["last_seen_at"], False),
        ("ix_platform_user_roles_username", "platform_user_roles", ["username"], True),
        ("ix_platform_user_roles_role", "platform_user_roles", ["role"], False),
    ):
        _ensure_index(name, table, columns, unique=unique)


def upgrade() -> None:
    bind = op.get_bind()
    _create_baseline_tables()

    snapshot_columns = _columns("node_snapshots")
    if "health_reason" not in snapshot_columns:
        op.add_column(
            "node_snapshots",
            sa.Column("health_reason", sa.Text(), nullable=False, server_default=""),
        )
    if "source_status" not in snapshot_columns:
        op.add_column(
            "node_snapshots",
            sa.Column("source_status", sa.JSON(), nullable=False, server_default="{}"),
        )

    if bind.dialect.name == "postgresql":
        op.execute("CREATE EXTENSION IF NOT EXISTS vector")
        op.execute(
            """
            CREATE TABLE IF NOT EXISTS log_embeddings (
                id BIGSERIAL PRIMARY KEY,
                job_id VARCHAR(64) NOT NULL,
                filename TEXT NOT NULL,
                start_line INTEGER NOT NULL,
                end_line INTEGER NOT NULL,
                model VARCHAR(255) NOT NULL DEFAULT 'intfloat/multilingual-e5-small',
                content TEXT NOT NULL,
                embedding vector(384) NOT NULL,
                created_at TIMESTAMPTZ NOT NULL DEFAULT now()
            )
            """
        )
        op.execute(
            "CREATE INDEX IF NOT EXISTS ix_log_embeddings_job_id "
            "ON log_embeddings (job_id)"
        )
        op.execute(
            "CREATE INDEX IF NOT EXISTS ix_log_embeddings_cosine "
            "ON log_embeddings USING hnsw (embedding vector_cosine_ops)"
        )


def downgrade() -> None:
    # The baseline may be applied to a pre-existing create_all database.
    # Destructive downgrade would risk deleting tables that predate Alembic.
    pass
