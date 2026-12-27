CREATE EXTENSION IF NOT EXISTS vector;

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
);

CREATE INDEX IF NOT EXISTS ix_log_embeddings_job_id
    ON log_embeddings (job_id);

CREATE INDEX IF NOT EXISTS ix_log_embeddings_cosine
    ON log_embeddings USING hnsw (embedding vector_cosine_ops);
