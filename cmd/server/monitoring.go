package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const monitorObjective = "서비스 실패와 자원 부족을 감시"

func epochNow() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func (a *accounts) serveMonitoring(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/monitoring"
	if a.roles == nil || r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/")
	overview := r.URL.Path == prefix && r.Method == "GET"
	configure := len(parts) == 1 && r.URL.Path != prefix && r.Method == "PUT"
	request := len(parts) == 2 && parts[1] == "run" && r.Method == "POST"
	history := len(parts) == 2 && parts[1] == "runs" && r.Method == "GET"
	if !overview && !configure && !request && !history {
		return false
	}
	user, ok := a.authorize(w, r, configure)
	if !ok {
		return true
	}
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	now := epochNow()
	if overview {
		rows, err := a.roles.Query(ctx, `SELECT n.node_id,n.hostname,COALESCE(t.enabled,false),COALESCE(t.requested,false),
  COALESCE(t.interval,300),COALESCE(t.objective,$1),COALESCE(t.phase,'idle'),COALESCE(t.lease_until,0),COALESCE(t.latest,'{}'::json)
  FROM nodes n LEFT JOIN monitor_targets t ON t.node_id=n.node_id ORDER BY n.hostname`, monitorObjective)
		if err != nil {
			authError(w, 503, "Monitoring storage unavailable")
			return true
		}
		targets := []map[string]any{}
		for rows.Next() {
			var id, host, objective, phase string
			var enabled, requested bool
			var interval int
			var lease float64
			var latest map[string]any
			if err = rows.Scan(&id, &host, &enabled, &requested, &interval, &objective, &phase, &lease, &latest); err != nil {
				break
			}
			if latest == nil {
				latest = map[string]any{}
			}
			collected, _ := latest["collected_at"].(float64)
			stale := len(latest) == 0 || now-collected > float64(max(120, interval*2))
			health := "unknown"
			if !stale {
				if value, ok := latest["health"].(string); ok {
					health = value
				}
			}
			if lease <= now {
				phase = "idle"
			}
			targets = append(targets, map[string]any{"node_id": id, "hostname": host, "enabled": enabled, "requested": requested, "interval": interval, "objective": objective, "phase": phase, "stale": stale, "health": health, "latest": latest})
		}
		rows.Close()
		if err != nil || rows.Err() != nil {
			authError(w, 503, "Monitoring storage unavailable")
			return true
		}
		var seen time.Time
		_ = a.roles.QueryRow(ctx, "SELECT last_seen_at FROM worker_heartbeats WHERE worker_name='monitor-agent'").Scan(&seen)
		seconds := float64(0)
		if !seen.IsZero() {
			seconds = float64(seen.UnixNano()) / 1e9
		}
		writeJSON(w, 200, map[string]any{"targets": targets, "worker_ready": now-seconds < 300, "worker_seen": seconds})
		return true
	}
	id := parts[0]
	if history {
		rows, err := a.roles.Query(ctx, "SELECT id,started,finished,actor,result FROM monitor_runs WHERE node_id=$1 ORDER BY started DESC LIMIT 20", id)
		if err != nil {
			authError(w, 503, "Monitoring storage unavailable")
			return true
		}
		defer rows.Close()
		runs := []map[string]any{}
		for rows.Next() {
			var runID, actor string
			var started, finished float64
			var result map[string]any
			if err = rows.Scan(&runID, &started, &finished, &actor, &result); err != nil {
				break
			}
			runs = append(runs, map[string]any{"id": runID, "started": started, "finished": finished, "actor": actor, "result": result})
		}
		if err != nil || rows.Err() != nil {
			authError(w, 503, "Monitoring storage unavailable")
			return true
		}
		writeJSON(w, 200, map[string]any{"runs": runs})
		return true
	}
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		authError(w, 503, "Monitoring storage unavailable")
		return true
	}
	defer tx.Rollback(ctx)
	var exists bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE node_id=$1)", id).Scan(&exists); err != nil {
		authError(w, 503, "Monitoring storage unavailable")
		return true
	}
	if !exists {
		authError(w, 404, "등록된 서버가 없습니다.")
		return true
	}
	if _, err = tx.Exec(ctx, `INSERT INTO monitor_targets(node_id,enabled,requested,interval,objective,actor,next_due,lease_until,token,phase,latest)
 VALUES($1,false,false,300,$2,'',0,0,'','idle','{}') ON CONFLICT(node_id) DO NOTHING`, id, monitorObjective); err != nil {
		authError(w, 503, "Monitoring storage unavailable")
		return true
	}
	action := "monitor-request"
	detail := map[string]any{}
	if configure {
		var input struct {
			Enabled   bool   `json:"enabled"`
			Interval  int    `json:"interval"`
			Objective string `json:"objective"`
		}
		input.Interval = 300
		input.Objective = monitorObjective
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Interval < 60 || input.Interval > 86400 || utf8.RuneCountInString(input.Objective) < 3 || utf8.RuneCountInString(input.Objective) > 500 {
			authError(w, 422, "Invalid monitor settings")
			return true
		}
		_, err = tx.Exec(ctx, "UPDATE monitor_targets SET enabled=$2,interval=$3,objective=$4,actor=$5,next_due=$6,requested=CASE WHEN $2 THEN requested ELSE false END WHERE node_id=$1", id, input.Enabled, input.Interval, input.Objective, user, now)
		action = "monitor-configure"
		detail = map[string]any{"enabled": input.Enabled, "interval": input.Interval}
	} else {
		result, e := tx.Exec(ctx, "UPDATE monitor_targets SET requested=true,actor=$2 WHERE node_id=$1 AND lease_until<=$3 AND NOT requested", id, user, now)
		err = e
		if err == nil && result.RowsAffected() != 1 {
			authError(w, 409, "이미 실행 중이거나 대기 중입니다.")
			return true
		}
	}
	if err != nil {
		authError(w, 503, "Monitoring update failed")
		return true
	}
	encoded, _ := json.Marshal(detail)
	if _, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,user_token_hint,source,action,target,prompt,job_id,status,detail,transcript_path) VALUES($1,'','web',$2,$3,'','','completed',$4,'')", user, action, id, string(encoded)); err != nil || tx.Commit(ctx) != nil {
		authError(w, 503, "Monitoring update failed")
		return true
	}
	if request {
		writeJSON(w, 200, map[string]any{"ok": true, "message": "워커 실행 대기"})
	} else {
		writeJSON(w, 200, map[string]any{"ok": true})
	}
	return true
}
