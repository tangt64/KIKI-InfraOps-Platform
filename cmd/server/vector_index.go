package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func (a *accounts) buildVectorIndex(w http.ResponseWriter, r *http.Request, id, dir string) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	if err := os.MkdirAll(dir, 0700); err != nil {
		authError(w, 500, "Artifact directory unavailable")
		return
	}
	output, err := os.CreateTemp(dir, ".vector-index-*.json")
	if err != nil {
		authError(w, 500, "Index storage unavailable")
		return
	}
	output.Close()
	defer os.Remove(output.Name())
	cmd := exec.CommandContext(ctx, setting("KIKI_EMBEDDING_PYTHON", "python"), "scripts/build_log_vector_index.py", "--job-dir", dir, "--output", output.Name(), "--model", setting("EMBEDDING_MODEL", "intfloat/multilingual-e5-small"), "--dimensions", setting("EMBEDDING_DIMENSIONS", "384"), "--device", setting("EMBEDDING_DEVICE", "cpu"), "--batch-size", setting("EMBEDDING_BATCH_SIZE", "16"))
	logs, runErr := cmd.CombinedOutput()
	log := redactText(string(logs))
	if err = os.WriteFile(filepath.Join(dir, "vector-index-build.log"), []byte(log), 0600); err != nil {
		authError(w, 500, "Index log persistence failed")
		return
	}
	if runErr != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "summary": "Log vector index build failed", "log": log})
		return
	}
	var index struct {
		Model      string     `json:"model"`
		Dimensions int        `json:"dimensions"`
		Chunks     []ragChunk `json:"chunks"`
	}
	data, err := os.ReadFile(output.Name())
	if err != nil || json.Unmarshal(data, &index) != nil || index.Model == "" || index.Dimensions < 1 {
		writeJSON(w, 200, map[string]any{"ok": false, "summary": "Invalid log vector index", "log": log})
		return
	}
	if err = os.Rename(output.Name(), filepath.Join(dir, "log_vector_index.json")); err != nil {
		authError(w, 500, "Index persistence failed")
		return
	}
	summary := "Log vector index build succeeded"
	backend := setting("RAG_BACKEND", "auto")
	if backend == "auto" || backend == "pgvector" {
		synced, err := a.syncVectorIndex(ctx, id, index.Model, index.Dimensions, index.Chunks)
		if err != nil {
			summary += "; pgvector sync skipped"
		} else {
			summary += fmt.Sprintf("; pgvector synced chunks=%d", synced)
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "summary": summary, "log": log})
}

func (a *accounts) syncVectorIndex(ctx context.Context, id, model string, dimensions int, chunks []ragChunk) (int, error) {
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "DELETE FROM log_embeddings WHERE job_id=$1", id); err != nil {
		return 0, err
	}
	count := 0
	for _, chunk := range chunks {
		if len(chunk.Vector) != dimensions {
			continue
		}
		literal, err := json.Marshal(chunk.Vector)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO log_embeddings(job_id,filename,start_line,end_line,model,content,embedding)
   VALUES($1,$2,$3,$4,$5,$6,CAST($7 AS vector))`, id, chunk.Filename, chunk.Start, chunk.End, model, redactText(chunk.Text), string(literal)); err != nil {
			return 0, err
		}
		count++
	}
	return count, tx.Commit(ctx)
}
