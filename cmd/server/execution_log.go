package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (a *accounts) serveExecutionLog(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.Method != "GET" || !strings.HasPrefix(r.URL.Path, "/api/jobs/") {
		return false
	}
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/jobs/"), "/")
	if len(p) != 4 || p[1] != "execution" || (p[2] != "run" && p[2] != "dryrun") || (p[3] != "log" && p[3] != "metadata") {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	if !inventoryName.MatchString(p[0]) || p[0] == "." || p[0] == ".." {
		authError(w, 404, "Job not found")
		return true
	}
	var exists bool
	if a.roles.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM jobs WHERE job_id=$1)", p[0]).Scan(&exists) != nil || !exists {
		authError(w, 404, "Job not found")
		return true
	}
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", p[0])
	name := p[2] + ".log"
	if p[3] == "metadata" {
		name = p[2] + "-execution.json"
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		authError(w, 404, "Execution artifact unavailable")
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	if p[3] == "metadata" {
		var v any
		if json.Unmarshal(data, &v) != nil {
			authError(w, 500, "Invalid metadata")
			return true
		}
		writeJSON(w, 200, v)
		return true
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+p[0]+`-`+name+`"`)
	}
	_, _ = w.Write([]byte(redactText(string(data))))
	return true
}
