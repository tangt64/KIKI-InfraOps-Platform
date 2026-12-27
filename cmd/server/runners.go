package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strings"
	"time"
)

// Admission is serialized briefly in PostgreSQL; execution never holds a transaction.
func (a *accounts) queueJob(ctx context.Context, j jobRecord, operation, expected string, route runnerRoute) (int64, error) {
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if operation == "run" && requireSecondApproval(j.Inventory) {
		if err := checkApprovers(ctx, tx, j.ID); err != nil {
			return 0, err
		}
	}
	var id int64
	names := make([]string, 0, len(route.Peers))
	for name := range route.Peers {
		names = append(names, name)
	}
	if err = tx.QueryRow(ctx, `INSERT INTO runner_queue(job_id,operation,state,remote_pool,eligible_peers,min_available_mb,min_disk_mb) VALUES($1,$2,'QUEUED',$3,$4,$5,$6) RETURNING id`, j.ID, operation, route.Pool, names, route.MinMemory, route.MinDisk).Scan(&id); err != nil {
		return 0, err
	}
	if route.Recover && route.actor != "" {
		if _, err = tx.Exec(ctx, "UPDATE runner_queue SET recovery_actor=$2,recovery_route=$3 WHERE id=$1", id, route.actor, routeSignature(route)); err != nil {
			return 0, err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE jobs SET status='QUEUED' ,updated_at=now() WHERE job_id=$1 AND status=$2
 AND updated_at=$3 AND inventory=$4 AND group_name=$5 AND (NOT $6::boolean OR dual_approved_at=updated_at)`,
		j.ID, expected, j.Updated, j.Inventory, j.Group, operation == "run" && requireSecondApproval(j.Inventory))
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() != 1 {
		return 0, errors.New("job state changed")
	}
	return id, tx.Commit(ctx)
}
func (a *accounts) claimRunner(ctx context.Context, id int64, job string, route runnerRoute) (string, error) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		runner, err := a.tryRunner(ctx, id, job, route)
		if err != nil || runner != "" {
			return runner, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}
func (a *accounts) tryRunner(ctx context.Context, id int64, job string, route runnerRoute) (string, error) {
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	// Contending pollers should release their pool connection instead of
	// waiting on another claim. The queue query still enforces FIFO.
	var locked bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(849173521)`).Scan(&locked); err != nil || !locked {
		return "", err
	}
	var runner string
	if route.Pool != "" {
		names := []string{}
		for name := range route.Peers {
			names = append(names, name)
		}
		err = tx.QueryRow(ctx, `SELECT p.name FROM runner_peers p WHERE p.pool=$2 AND p.name=ANY($3::text[])
 AND p.heartbeat>now()-interval '90 seconds'
 AND NOT EXISTS(SELECT 1 FROM runner_queue q WHERE q.state='RUNNING' AND q.peer=p.name)
 AND $1=(SELECT min(id) FROM runner_queue WHERE state='QUEUED' AND remote_pool=$2 AND p.name=ANY(eligible_peers)
 AND p.available_mb >= min_available_mb AND p.disk_mb >= min_disk_mb)
 ORDER BY p.load_one/p.cpu_count,p.available_mb DESC,p.name LIMIT 1`, id, route.Pool, names).Scan(&runner)
	} else {
		err = tx.QueryRow(ctx, `SELECT r.name FROM local_runners r
 LEFT JOIN runner_queue q ON q.runner=r.name AND q.state='RUNNING'
 WHERE r.enabled AND $1=(SELECT min(id) FROM runner_queue WHERE state='QUEUED' AND remote_pool='')
 GROUP BY r.name HAVING count(q.id)<r.capacity
 ORDER BY count(q.id)::numeric/r.capacity,r.name LIMIT 1`, id).Scan(&runner)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if runner == "" {
		return "", nil
	}
	var operation string
	if err = tx.QueryRow(ctx, "SELECT operation FROM runner_queue WHERE id=$1 AND job_id=$2 AND state='QUEUED' FOR UPDATE", id, job).Scan(&operation); err != nil {
		return "", err
	}
	if operation == "run" {
		if err = checkApprovers(ctx, tx, job); err != nil {
			return "", err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE runner_queue SET state='RUNNING',runner=CASE WHEN remote_pool='' THEN $2::text END,peer=CASE WHEN remote_pool<>'' THEN $2::text END,started_at=clock_timestamp() WHERE id=$1 AND state='QUEUED' AND remote_pool=$3`, id, runner, route.Pool)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errors.New("queue state changed")
	}
	tag, err = tx.Exec(ctx, `UPDATE jobs SET status='RUNNING',updated_at=now() WHERE job_id=$1 AND status='QUEUED'`, job)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errors.New("job state changed")
	}
	return runner, tx.Commit(ctx)
}
func (a *accounts) finishRunner(id int64, state string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = a.roles.Exec(ctx, `UPDATE runner_queue SET state=$2,finished_at=clock_timestamp() WHERE id=$1 AND state IN ('QUEUED','RUNNING')`, id, state)
}
func (a *accounts) serveRunners(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || (r.URL.Path != "/api/runners" && r.URL.Path != "/api/runners/queue") {
		return false
	}
	if r.Method != "GET" && r.Method != "POST" && r.Method != "PUT" {
		return false
	}
	if _, ok := a.authorize(w, r, r.Method != "GET"); !ok {
		return true
	}
	ctx := r.Context()
	if r.Method != "GET" {
		if r.URL.Path != "/api/runners" {
			authError(w, 405, "Invalid operation")
			return true
		}
		var in struct {
			Name     string `json:"name"`
			Capacity int    `json:"capacity"`
			Enabled  bool   `json:"enabled"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		in.Enabled = true
		if json.NewDecoder(r.Body).Decode(&in) != nil || !inventoryName.MatchString(in.Name) || in.Name == "." || in.Name == ".." || in.Capacity < 1 || in.Capacity > 32 {
			authError(w, 400, "Invalid runner settings")
			return true
		}
		query := `INSERT INTO local_runners(name,capacity,enabled) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`
		if r.Method == "PUT" {
			query = `UPDATE local_runners SET capacity=$2,enabled=$3 WHERE name=$1`
		}
		tag, err := a.roles.Exec(ctx, query, in.Name, in.Capacity, in.Enabled)
		if err != nil || tag.RowsAffected() != 1 {
			authError(w, 409, "Runner already exists or unavailable")
			return true
		}
		writeJSON(w, 200, in)
		return true
	}
	query := `SELECT json_build_object('name',r.name,'capacity',r.capacity,'enabled',r.enabled,'running',count(q.id),'status',CASE WHEN NOT r.enabled THEN CASE WHEN count(q.id)>0 THEN 'DRAINING' ELSE 'DISABLED' END WHEN count(q.id)>=r.capacity THEN 'BUSY' ELSE 'ONLINE' END) FROM local_runners r LEFT JOIN runner_queue q ON r.name=q.runner AND q.state='RUNNING' GROUP BY r.name ORDER BY r.name`
	if strings.HasSuffix(r.URL.Path, "/queue") {
		query = `SELECT row_to_json(q) FROM (SELECT id,job_id,operation,coalesce(peer,runner) runner,remote_pool,state,queued_at,started_at,finished_at FROM runner_queue ORDER BY id DESC LIMIT 100) q`
	}
	rows, err := a.roles.Query(ctx, query)
	if err != nil {
		authError(w, 503, "Runner storage unavailable")
		return true
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var item json.RawMessage
		if err = rows.Scan(&item); err != nil {
			authError(w, 503, "Runner storage unavailable")
			return true
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		authError(w, 503, "Runner storage unavailable")
		return true
	}
	writeJSON(w, 200, map[string]any{"items": items})
	return true
}
