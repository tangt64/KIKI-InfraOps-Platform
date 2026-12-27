CREATE TABLE IF NOT EXISTS jobs (
    id SERIAL PRIMARY KEY,
    job_id VARCHAR(64) NOT NULL,
    title VARCHAR(255) NOT NULL,
    prompt TEXT NOT NULL,
    inventory VARCHAR(64) NOT NULL,
    group_name VARCHAR(128) NOT NULL,
    constraints TEXT NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'created',
    summary TEXT NOT NULL DEFAULT '',
    generated_yaml TEXT NOT NULL DEFAULT '',
    validation_summary TEXT NOT NULL DEFAULT '',
    dryrun_summary TEXT NOT NULL DEFAULT '',
    run_summary TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS activity_logs (
    id SERIAL PRIMARY KEY,
    username VARCHAR(128) NOT NULL DEFAULT '',
    user_token_hint VARCHAR(32) NOT NULL DEFAULT '',
    source VARCHAR(64) NOT NULL DEFAULT 'web',
    action VARCHAR(96) NOT NULL,
    target VARCHAR(128) NOT NULL DEFAULT '',
    prompt TEXT NOT NULL DEFAULT '',
    job_id VARCHAR(64) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'started',
    detail TEXT NOT NULL DEFAULT '',
    transcript_path TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS nodes (
    id SERIAL PRIMARY KEY,
    node_id VARCHAR(255) NOT NULL,
    inventory VARCHAR(64) NOT NULL,
    hostname VARCHAR(255) NOT NULL,
    address VARCHAR(512) NOT NULL DEFAULT '',
    groups JSON NOT NULL DEFAULT '[]',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    health_status VARCHAR(32) NOT NULL DEFAULT 'unknown',
    last_seen_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (inventory, hostname)
);

CREATE TABLE IF NOT EXISTS node_snapshots (
    id SERIAL PRIMARY KEY,
    node_id VARCHAR(255) NOT NULL,
    collection_id VARCHAR(64) NOT NULL,
    collected_at TIMESTAMPTZ NOT NULL,
    cpu_load_1m DOUBLE PRECISION,
    cpu_vcpus INTEGER,
    memory_used_percent DOUBLE PRECISION,
    disk_max_used_percent DOUBLE PRECISION,
    failed_service_count INTEGER NOT NULL DEFAULT '0',
    critical_log_count INTEGER NOT NULL DEFAULT '0',
    health_status VARCHAR(32) NOT NULL DEFAULT 'unknown',
    health_reason TEXT NOT NULL DEFAULT '',
    source_status JSON NOT NULL DEFAULT '{}',
    payload JSON NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS collection_runs (
    id SERIAL PRIMARY KEY,
    collection_id VARCHAR(64) NOT NULL,
    kind VARCHAR(32) NOT NULL DEFAULT 'status',
    inventory VARCHAR(64) NOT NULL,
    group_name VARCHAR(128) NOT NULL DEFAULT 'all',
    status VARCHAR(32) NOT NULL DEFAULT 'started',
    node_count INTEGER NOT NULL DEFAULT '0',
    summary TEXT NOT NULL DEFAULT '',
    artifact_dir TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS analysis_runs (
    id SERIAL PRIMARY KEY,
    analysis_id VARCHAR(64) NOT NULL,
    node_id VARCHAR(255) NOT NULL,
    snapshot_id INTEGER,
    model VARCHAR(255) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'completed',
    summary TEXT NOT NULL DEFAULT '',
    evidence JSON NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS worker_heartbeats (
    id SERIAL PRIMARY KEY,
    worker_name VARCHAR(128) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'starting',
    detail JSON NOT NULL DEFAULT '{}',
    last_seen_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS platform_user_roles (
    id SERIAL PRIMARY KEY,
    username VARCHAR(128) NOT NULL,
    role VARCHAR(32) NOT NULL DEFAULT 'viewer',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS ix_jobs_id ON jobs (id);

CREATE UNIQUE INDEX IF NOT EXISTS ix_jobs_job_id ON jobs (job_id);

CREATE INDEX IF NOT EXISTS ix_jobs_status ON jobs (status);

CREATE INDEX IF NOT EXISTS ix_jobs_inventory ON jobs (inventory);

CREATE INDEX IF NOT EXISTS ix_jobs_group_name ON jobs (group_name);

CREATE INDEX IF NOT EXISTS ix_activity_logs_id ON activity_logs (id);

CREATE INDEX IF NOT EXISTS ix_activity_logs_username ON activity_logs (username);

CREATE INDEX IF NOT EXISTS ix_activity_logs_user_token_hint ON activity_logs (user_token_hint);

CREATE INDEX IF NOT EXISTS ix_activity_logs_source ON activity_logs (source);

CREATE INDEX IF NOT EXISTS ix_activity_logs_action ON activity_logs (action);

CREATE INDEX IF NOT EXISTS ix_activity_logs_target ON activity_logs (target);

CREATE INDEX IF NOT EXISTS ix_activity_logs_job_id ON activity_logs (job_id);

CREATE INDEX IF NOT EXISTS ix_activity_logs_status ON activity_logs (status);

CREATE INDEX IF NOT EXISTS ix_activity_logs_created_at ON activity_logs (created_at);

CREATE UNIQUE INDEX IF NOT EXISTS ix_nodes_node_id ON nodes (node_id);

CREATE INDEX IF NOT EXISTS ix_nodes_health_status ON nodes (health_status);

CREATE INDEX IF NOT EXISTS ix_nodes_inventory ON nodes (inventory);

CREATE INDEX IF NOT EXISTS ix_nodes_hostname ON nodes (hostname);

CREATE INDEX IF NOT EXISTS ix_nodes_enabled ON nodes (enabled);

CREATE INDEX IF NOT EXISTS ix_nodes_last_seen_at ON nodes (last_seen_at);

CREATE INDEX IF NOT EXISTS ix_node_snapshots_node_id ON node_snapshots (node_id);

CREATE INDEX IF NOT EXISTS ix_node_snapshots_collection_id ON node_snapshots (collection_id);

CREATE INDEX IF NOT EXISTS ix_node_snapshots_collected_at ON node_snapshots (collected_at);

CREATE INDEX IF NOT EXISTS ix_node_snapshots_health_status ON node_snapshots (health_status);

CREATE UNIQUE INDEX IF NOT EXISTS ix_collection_runs_collection_id ON collection_runs (collection_id);

CREATE INDEX IF NOT EXISTS ix_collection_runs_kind ON collection_runs (kind);

CREATE INDEX IF NOT EXISTS ix_collection_runs_inventory ON collection_runs (inventory);

CREATE INDEX IF NOT EXISTS ix_collection_runs_status ON collection_runs (status);

CREATE INDEX IF NOT EXISTS ix_collection_runs_created_at ON collection_runs (created_at);

CREATE UNIQUE INDEX IF NOT EXISTS ix_analysis_runs_analysis_id ON analysis_runs (analysis_id);

CREATE INDEX IF NOT EXISTS ix_analysis_runs_node_id ON analysis_runs (node_id);

CREATE INDEX IF NOT EXISTS ix_analysis_runs_snapshot_id ON analysis_runs (snapshot_id);

CREATE INDEX IF NOT EXISTS ix_analysis_runs_status ON analysis_runs (status);

CREATE INDEX IF NOT EXISTS ix_analysis_runs_created_at ON analysis_runs (created_at);

CREATE UNIQUE INDEX IF NOT EXISTS ix_worker_heartbeats_worker_name ON worker_heartbeats (worker_name);

CREATE INDEX IF NOT EXISTS ix_worker_heartbeats_status ON worker_heartbeats (status);

CREATE INDEX IF NOT EXISTS ix_worker_heartbeats_last_seen_at ON worker_heartbeats (last_seen_at);

CREATE UNIQUE INDEX IF NOT EXISTS ix_platform_user_roles_username ON platform_user_roles (username);

CREATE INDEX IF NOT EXISTS ix_platform_user_roles_role ON platform_user_roles (role);

CREATE TABLE IF NOT EXISTS monitor_targets (
    node_id VARCHAR(255) PRIMARY KEY,
    enabled BOOLEAN NOT NULL,
    requested BOOLEAN NOT NULL,
    interval INTEGER NOT NULL,
    objective TEXT NOT NULL,
    actor VARCHAR(128) NOT NULL,
    next_due DOUBLE PRECISION NOT NULL,
    lease_until DOUBLE PRECISION NOT NULL,
    token VARCHAR(64) NOT NULL,
    phase VARCHAR(32) NOT NULL,
    latest JSON NOT NULL
);

CREATE TABLE IF NOT EXISTS monitor_runs (
    id VARCHAR(64) PRIMARY KEY,
    node_id VARCHAR(255) NOT NULL,
    started DOUBLE PRECISION NOT NULL,
    finished DOUBLE PRECISION NOT NULL,
    actor VARCHAR(128) NOT NULL,
    result JSON NOT NULL
);

CREATE INDEX IF NOT EXISTS ix_monitor_runs_node_id ON monitor_runs (node_id);

CREATE INDEX IF NOT EXISTS ix_monitor_runs_started ON monitor_runs (started);

CREATE TABLE IF NOT EXISTS job_templates (
    id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    source_job_id VARCHAR(64) NOT NULL,
    inventory VARCHAR(64) NOT NULL,
    group_name VARCHAR(128) NOT NULL,
    owner VARCHAR(128) NOT NULL,
    payload JSON NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS job_schedules (
    id VARCHAR(64) PRIMARY KEY,
    template_id VARCHAR(64) NOT NULL REFERENCES job_templates(id) ON DELETE CASCADE,
    owner VARCHAR(128) NOT NULL,
    next_run TIMESTAMPTZ NOT NULL,
    interval_seconds INTEGER NOT NULL,
    enabled BOOLEAN NOT NULL,
    last_job_id VARCHAR(64) NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS ix_job_schedules_due ON job_schedules (enabled, next_run);
ALTER TABLE job_schedules ADD COLUMN IF NOT EXISTS expression TEXT NOT NULL DEFAULT '';
ALTER TABLE job_schedules ADD COLUMN IF NOT EXISTS timezone TEXT NOT NULL DEFAULT 'UTC';
CREATE TABLE IF NOT EXISTS webhook_events (
 id BIGSERIAL PRIMARY KEY, destination TEXT NOT NULL, kind TEXT NOT NULL,
 resource TEXT NOT NULL, status TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 attempts INTEGER NOT NULL DEFAULT 0, due TIMESTAMPTZ NOT NULL DEFAULT now(),
 delivered_at TIMESTAMPTZ, response_code INTEGER
);
CREATE INDEX IF NOT EXISTS webhook_due ON webhook_events(destination,due) WHERE delivered_at IS NULL AND attempts<5;
CREATE TABLE IF NOT EXISTS scheduler_health (
 singleton BOOLEAN PRIMARY KEY CHECK(singleton), heartbeat TIMESTAMPTZ NOT NULL
);

ALTER TABLE node_snapshots ADD COLUMN IF NOT EXISTS health_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE node_snapshots ADD COLUMN IF NOT EXISTS source_status JSON NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS local_runners (
 name TEXT PRIMARY KEY, capacity INTEGER NOT NULL CHECK(capacity BETWEEN 1 AND 32), enabled BOOLEAN NOT NULL DEFAULT true, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO local_runners(name,capacity) VALUES('local-runner',1) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS runner_queue (
 id BIGSERIAL PRIMARY KEY, job_id TEXT NOT NULL, operation TEXT NOT NULL, runner TEXT REFERENCES local_runners(name), state TEXT NOT NULL, queued_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(), started_at TIMESTAMPTZ, finished_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS runner_queue_active_job ON runner_queue(job_id) WHERE state IN ('QUEUED','RUNNING');
ALTER TABLE runner_queue ADD COLUMN IF NOT EXISTS peer TEXT;
ALTER TABLE runner_queue ADD COLUMN IF NOT EXISTS recovery_actor TEXT;
ALTER TABLE runner_queue ADD COLUMN IF NOT EXISTS recovery_route TEXT;
ALTER TABLE runner_queue ADD COLUMN IF NOT EXISTS remote_pool TEXT NOT NULL DEFAULT '';
ALTER TABLE runner_queue ADD COLUMN IF NOT EXISTS eligible_peers TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE runner_queue ADD COLUMN IF NOT EXISTS min_available_mb BIGINT NOT NULL DEFAULT 0;
ALTER TABLE runner_queue ADD COLUMN IF NOT EXISTS min_disk_mb BIGINT NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS dual_approved_at TIMESTAMPTZ;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS dual_vote_revision TIMESTAMPTZ;
CREATE UNIQUE INDEX IF NOT EXISTS runner_peer_active ON runner_queue(peer) WHERE state='RUNNING' AND peer IS NOT NULL;
CREATE TABLE IF NOT EXISTS ops_workflows (
 id TEXT PRIMARY KEY, owner TEXT NOT NULL, name TEXT NOT NULL,
 nodes JSONB NOT NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ops_workflows_owner ON ops_workflows(owner,updated_at DESC);
CREATE TABLE IF NOT EXISTS workflow_events(
 owner TEXT NOT NULL, event_id TEXT NOT NULL, source_id TEXT NOT NULL,
 workflow_id TEXT NOT NULL REFERENCES ops_workflows(id), created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY(owner,event_id)
);
CREATE TABLE IF NOT EXISTS runner_peers (
 name TEXT PRIMARY KEY, pool TEXT NOT NULL, heartbeat TIMESTAMPTZ NOT NULL,
 cpu_count INTEGER NOT NULL, available_mb BIGINT NOT NULL, disk_mb BIGINT NOT NULL, load_one REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS job_votes (
 job_id TEXT NOT NULL, revision TIMESTAMPTZ NOT NULL, actor TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY(job_id,revision,actor)
);
CREATE TABLE IF NOT EXISTS inventory_policy (
 singleton BOOLEAN PRIMARY KEY CHECK(singleton), revision BIGINT NOT NULL DEFAULT 0,
 enabled BOOLEAN NOT NULL DEFAULT false, teams JSONB NOT NULL DEFAULT '{}'
);
INSERT INTO inventory_policy(singleton) VALUES(true) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS incident_recoveries (
 incident_id TEXT PRIMARY KEY, owner TEXT NOT NULL, source_job TEXT NOT NULL,
 signals JSONB NOT NULL, event_count INTEGER NOT NULL, template_id TEXT,
 recovery_job TEXT UNIQUE, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE incident_recoveries ADD COLUMN IF NOT EXISTS http_readings JSONB;
CREATE TABLE IF NOT EXISTS template_events (
 owner TEXT NOT NULL, event_id TEXT NOT NULL, template_id TEXT NOT NULL, job_id TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY(owner,event_id)
);
CREATE TABLE IF NOT EXISTS builder_revisions (
 id BIGSERIAL PRIMARY KEY, owner TEXT NOT NULL, title TEXT NOT NULL,
 inventory TEXT NOT NULL, group_name TEXT NOT NULL,
 blocks JSONB NOT NULL, dialogue JSONB NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS builder_revisions_owner ON builder_revisions(owner,id DESC);
ALTER TABLE builder_revisions ADD COLUMN IF NOT EXISTS git_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE builder_revisions ADD COLUMN IF NOT EXISTS git_file TEXT NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS git_sync_state (
 project TEXT PRIMARY KEY, config_id TEXT NOT NULL, lease BIGINT NOT NULL DEFAULT 1,
 next_at TIMESTAMPTZ NOT NULL, checked_at TIMESTAMPTZ, status TEXT NOT NULL,
 last_commit TEXT NOT NULL DEFAULT '', revision BIGINT
);
ALTER TABLE git_sync_state ADD COLUMN IF NOT EXISTS push_pending BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE git_sync_state ADD COLUMN IF NOT EXISTS push_digest TEXT NOT NULL DEFAULT '';
