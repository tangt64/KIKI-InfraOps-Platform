package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var nativeSchema string

const vectorSchema = `CREATE EXTENSION IF NOT EXISTS vector;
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
CREATE INDEX IF NOT EXISTS ix_log_embeddings_job_id ON log_embeddings (job_id);
CREATE INDEX IF NOT EXISTS ix_log_embeddings_cosine ON log_embeddings USING hnsw (embedding vector_cosine_ops);`

func migrateNative(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return errors.New("migration requires PostgreSQL")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(849173520)`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS alembic_version (version_num VARCHAR(32) NOT NULL PRIMARY KEY)`); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT version_num FROM alembic_version`)
	if err != nil {
		return err
	}
	versions := []string{}
	for rows.Next() {
		var version string
		if err = rows.Scan(&version); err != nil {
			rows.Close()
			return err
		}
		versions = append(versions, version)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if len(versions) > 1 {
		return errors.New("multiple Alembic heads; migration requires a single compatible revision")
	}
	if len(versions) == 1 {
		switch versions[0] {
		case "20260719_01", "20260911_01", "20261223_01", "20261223_02":
		default:
			return fmt.Errorf("unsupported existing schema revision %q", versions[0])
		}
	}
	if _, err = tx.Exec(ctx, nativeSchema); err != nil {
		return fmt.Errorf("apply native schema: %w", err)
	}
	var available bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name='vector')`).Scan(&available); err != nil {
		return err
	}
	backend := setting("RAG_BACKEND", "auto")
	if available && backend != "json" {
		if _, err = tx.Exec(ctx, vectorSchema); err != nil {
			return fmt.Errorf("apply pgvector schema: %w", err)
		}
	} else if backend == "pgvector" {
		return errors.New("pgvector extension is required by RAG_BACKEND=pgvector")
	}
	if len(versions) == 0 {
		_, err = tx.Exec(ctx, `INSERT INTO alembic_version(version_num) VALUES('20261223_02')`)
	} else {
		_, err = tx.Exec(ctx, `UPDATE alembic_version SET version_num='20261223_02'`)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
