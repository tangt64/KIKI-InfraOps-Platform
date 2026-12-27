package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *accounts) serveRemediation(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.Method != "POST" || !strings.HasPrefix(r.URL.Path, "/api/jobs/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/jobs/"), "/")
	stream := len(parts) == 4 && parts[3] == "stream"
	if !(len(parts) == 3 || stream) || parts[1] != "logs" || parts[2] != "remediate" {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	id := parts[0]
	if !inventoryName.MatchString(id) || id == "." || id == ".." {
		authError(w, 404, "Job not found")
		return true
	}
	job, err := scanJob(a.roles.QueryRow(r.Context(), "SELECT "+jobColumns+" FROM jobs WHERE job_id=$1", id))
	if err != nil {
		authError(w, 404, "Job not found")
		return true
	}
	if job.Status == "RUNNING" {
		authError(w, 409, "Job is running")
		return true
	}
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", id)
	report, err := analyzeLogs(id, dir)
	if err != nil || report.Count == 0 {
		authError(w, 400, "No log files found for this job")
		return true
	}
	emit := func(string, map[string]any) {}
	fail := func(message string) { authError(w, 502, message) }
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		emit = func(event string, payload map[string]any) {
			payload["event"] = event
			_ = json.NewEncoder(w).Encode(payload)
			if flush, ok := w.(http.Flusher); ok {
				flush.Flush()
			}
		}
		fail = func(message string) { emit("error", map[string]any{"message": message}) }
	}
	emit("start", map[string]any{"job_id": id, "message": "Starting LLM log remediation"})
	emit("analysis", map[string]any{"message": "Loaded job log analysis", "status": report.Status, "log_count": report.Count, "error_count": report.Errors, "warning_count": report.Warnings, "files": report.Files})
	queryParts := []string{job.Title, job.Prompt, job.Validation, job.Dryrun, job.Run}
	for _, file := range report.Files {
		queryParts = append(queryParts, file.Significant...)
	}
	query := redactText(strings.Join(queryParts, "\n"))
	rag := a.retrieveRAG(r.Context(), id, dir, query)
	emit("rag", map[string]any{"message": "Retrieved RAG log context", "query": query, "context": rag, "context_available": rag != ""})
	system := "[KIKI role:remediation] " + getPrompts().Remediation
	evidence, _ := json.Marshal(report)
	prompt := redactText(fmt.Sprintf("Job: %s\nInventory: %s\nAllowed group: %s\nRequest: %s\nExisting YAML:\n%s\nLog evidence:\n%s\nRetrieved context:\n%s\nReturn corrected Ansible JSON.", job.Title, job.Inventory, job.Group, job.Prompt, job.YAML, string(evidence), rag))
	emit("prompt", map[string]any{"message": "Built LLM messages", "system": system, "user": prompt})
	emit("llm_request", map[string]any{"message": "Calling LLM for corrected Ansible content"})
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	content, raw, err := llmChat(ctx, system, prompt, .1, stream, func(delta string) {
		emit("llm_delta", map[string]any{"delta": delta, "message": "LLM streaming delta"})
	})
	if err != nil {
		fail("LLM log remediation failed")
		return true
	}
	generated, err := parseGeneration(content)
	if err != nil {
		fail("LLM returned invalid remediation")
		return true
	}
	if stream {
		raw = map[string]any{"stream": true, "content": content}
	}
	if err = writeArtifactJSON(dir, "llm_log_fix_raw_response.json", raw); err != nil {
		fail("Remediation artifact unavailable")
		return true
	}
	emit("llm_response", map[string]any{"message": "LLM returned remediation content", "summary": generated.Summary, "playbook_yaml": generated.YAML, "files": generated.Files})
	// Claim the current job before replacing executable artifacts and revoke prior approval.
	result, err := a.roles.Exec(ctx, "UPDATE jobs SET status='CREATED',updated_at=now() WHERE job_id=$1 AND status=$2 AND updated_at=$3", id, job.Status, job.Updated)
	if err != nil || result.RowsAffected() != 1 {
		fail("Job state changed")
		return true
	}
	if err = replaceGenerated(dir, generated); err != nil {
		fail("Remediation file persistence failed")
		return true
	}
	if err = writeArtifactJSON(dir, "llm_log_fix_response.json", generated); err != nil {
		fail("Remediation result persistence failed")
		return true
	}
	updated, err := scanJob(a.roles.QueryRow(ctx, "UPDATE jobs SET status='GENERATED',summary=$2,generated_yaml=$3,validation_summary='',dryrun_summary='',run_summary='',updated_at=now() WHERE job_id=$1 AND status='CREATED' RETURNING "+jobColumns, id, generated.Summary, generated.YAML))
	if err != nil {
		fail("Remediation state persistence failed")
		return true
	}
	payload := map[string]any{"job": updated, "summary": generated.Summary, "playbook_yaml": generated.YAML, "files": generated.Files}
	if stream {
		payload["message"] = "Saved corrected generated content"
		emit("saved", payload)
		emit("done", map[string]any{"message": "LLM log remediation complete"})
	} else {
		writeJSON(w, 200, payload)
	}
	return true
}

// The prior executable artifacts are archived in a unique directory, allowing
// recovery if a filesystem write fails. The job remains unapproved until validation.
func replaceGenerated(dir string, result generationResult) error {
	backup, err := os.MkdirTemp(dir, "previous-generated-")
	if err != nil {
		return err
	}
	for _, name := range []string{"site.yml", "playbook.yml", "roles", "llm_bundle.json", "llm_response.json"} {
		source := filepath.Join(dir, name)
		if _, err = os.Lstat(source); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err = os.Rename(source, filepath.Join(backup, name)); err != nil {
			return err
		}
	}
	if len(result.Files) == 0 {
		if err = os.WriteFile(filepath.Join(dir, "playbook.yml"), []byte(result.YAML), 0600); err != nil {
			return err
		}
		return writeArtifactJSON(dir, "llm_response.json", result)
	}
	for _, file := range result.Files {
		rel := filepath.FromSlash(file.Path)
		if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
			return errors.New("Unsafe role path")
		}
		destination := filepath.Join(dir, rel)
		if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
			return err
		}
		if err = os.WriteFile(destination, []byte(file.Content), 0600); err != nil {
			return err
		}
	}
	return writeArtifactJSON(dir, "llm_bundle.json", result)
}
