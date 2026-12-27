package main

import (
	"context"
	"net/http"
	"time"
)

func (a *accounts) serveHealth(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "GET" {
		return false
	}
	switch r.URL.Path {
	case "/health":
		writeJSON(w, 200, map[string]string{"status": "ok", "app_name": setting("APP_NAME", "KIKI OPS"), "env": setting("APP_ENV", "dev")})
		return true
	case "/health/go":
		info := map[string]string{"status": "ok", "service": "kiki-ops-go"}
		if version := setting("KIKI_RELEASE", ""); version != "" {
			info["version"] = version
		}
		writeJSON(w, 200, info)
		return true
	case "/health/ready":
		if a.roles == nil {
			return false
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if a.roles.Ping(ctx) != nil || a.db.PingContext(ctx) != nil {
			writeJSON(w, 503, map[string]string{"status": "not_ready", "database": "unavailable"})
			return true
		}
		missing := []string{}
		for _, table := range []string{"activity_logs", "analysis_runs", "collection_runs", "job_schedules", "job_templates", "jobs", "monitor_runs", "monitor_targets", "node_snapshots", "nodes", "platform_user_roles", "worker_heartbeats"} {
			var present bool
			if err := a.roles.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&present); err != nil {
				writeJSON(w, 503, map[string]string{"status": "not_ready", "database": "unavailable"})
				return true
			}
			if !present {
				missing = append(missing, table)
			}
		}
		if len(missing) > 0 {
			writeJSON(w, 503, map[string]any{"status": "not_ready", "database": "ok", "missing_tables": missing})
			return true
		}
		writeJSON(w, 200, map[string]string{"status": "ready", "database": "ok"})
		return true
	}
	return false
}
