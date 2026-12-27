package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func applyCollectionRetention(ctx context.Context, pool *pgxpool.Pool, days int) error {
	cutoff := time.Now().UTC().AddDate(0, 0, -max(1, days))
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT collection_id,artifact_dir FROM collection_runs WHERE created_at<$1 AND status NOT IN ('queued','running','started') FOR UPDATE`, cutoff)
	if err != nil {
		return err
	}
	type expiredRun struct{ id, dir string }
	runs := []expiredRun{}
	for rows.Next() {
		var run expiredRun
		if err = rows.Scan(&run.id, &run.dir); err != nil {
			rows.Close()
			return err
		}
		runs = append(runs, run)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	jobs, err := filepath.Abs(filepath.Join(setting("DATA_DIR", "data"), "jobs"))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(jobs)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if root != nil {
		defer root.Close()
	}
	for _, run := range runs {
		// Only remove a collection's own direct artifact directory inside the configured jobs root.
		if root == nil || !strings.HasPrefix(run.id, "collection-") || !inventoryName.MatchString(run.id) {
			continue
		}
		path, err := filepath.Abs(run.dir)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(jobs, path)
		if err != nil || rel != run.id {
			continue
		}
		info, err := root.Lstat(rel)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err = root.RemoveAll(rel); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM analysis_runs WHERE created_at<$1`, cutoff); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM node_snapshots s WHERE s.created_at<$1 AND NOT EXISTS (SELECT 1 FROM collection_runs c WHERE c.collection_id=s.collection_id AND c.status IN ('queued','running','started'))`, cutoff); err != nil {
		return err
	}
	for _, run := range runs {
		if _, err = tx.Exec(ctx, `DELETE FROM collection_runs WHERE collection_id=$1`, run.id); err != nil {
			return err
		}
	}
	var vectorExists bool
	if err = tx.QueryRow(ctx, `SELECT to_regclass('log_embeddings') IS NOT NULL`).Scan(&vectorExists); err != nil {
		return err
	}
	if vectorExists && setting("RAG_BACKEND", "auto") != "json" {
		embeddingCutoff := time.Now().UTC().AddDate(0, 0, -max(1, integerSetting("EMBEDDING_RETENTION_DAYS", 30)))
		if _, err = tx.Exec(ctx, `DELETE FROM log_embeddings WHERE created_at<$1`, embeddingCutoff); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
