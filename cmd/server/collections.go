package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const collectionJSON = `json_build_object('collection_id',collection_id,'kind',kind,'inventory',inventory,'group_name',group_name,'status',status,'node_count',node_count,'summary',summary,'artifact_dir',artifact_dir,'started_at',started_at,'finished_at',finished_at,'created_at',created_at)`

func queueCollection(ctx context.Context, pool *pgxpool.Pool, inventory, group string) (map[string]any, error) {
	var item map[string]any
	if _, err := syncInventory(ctx, pool, inventory); err != nil {
		return item, err
	}
	token, err := randomHex(4)
	if err != nil {
		return item, err
	}
	id := "collection-" + time.Now().UTC().Format("20060102150405") + "-" + token
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", id)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return item, err
	}
	err = pool.QueryRow(ctx, "INSERT INTO collection_runs(collection_id,kind,inventory,group_name,status,node_count,summary,artifact_dir) VALUES($1,'status',$2,$3,'queued',0,'',$4) RETURNING "+collectionJSON, id, inventory, group, dir).Scan(&item)
	return item, err
}

func observabilityQuery(ctx context.Context, base, path string, params url.Values) (map[string]any, error) {
	if base == "" {
		return nil, errors.New("unconfigured")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(base, "/")+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, errors.New("source unavailable")
	}
	var result map[string]any
	err = json.NewDecoder(response.Body).Decode(&result)
	return result, err
}

func sourceResults(payload map[string]any) []any {
	data, _ := payload["data"].(map[string]any)
	rows, _ := data["result"].([]any)
	return rows
}

func collectSources(ctx context.Context, hostname string) (map[string]any, []any) {
	prometheus := map[string]any{"status": "unconfigured", "up": nil, "error": ""}
	loki := map[string]any{"status": "unconfigured", "error": ""}
	events := []any{}
	if base := setting("PROMETHEUS_BASE_URL", ""); base != "" {
		payload, err := observabilityQuery(ctx, base, "/api/v1/query", url.Values{"query": {`up{job="vm-node-exporter",node=` + strconv.Quote(hostname) + `}`}})
		if err != nil {
			prometheus["status"] = "unavailable"
			prometheus["error"] = "Prometheus request failed"
		} else {
			rows := sourceResults(payload)
			prometheus["status"] = "missing"
			if len(rows) > 0 {
				row, _ := rows[0].(map[string]any)
				value, _ := row["value"].([]any)
				if len(value) > 0 {
					n, e := strconv.ParseFloat(fmt.Sprint(value[len(value)-1]), 64)
					if e == nil {
						prometheus["status"] = "ok"
						prometheus["up"] = n == 1
					}
				}
			}
		}
	}
	if base := setting("LOKI_BASE_URL", ""); base != "" {
		end := time.Now()
		start := end.Add(-time.Duration(integerSetting("LOKI_LOOKBACK_MINUTES", 30)) * time.Minute)
		payload, err := observabilityQuery(ctx, base, "/loki/api/v1/query_range", url.Values{"query": {`{host=` + strconv.Quote(hostname) + `} |~ "(?i)error|fatal|critical|panic|oom|failed"`}, "start": {strconv.FormatInt(start.UnixNano(), 10)}, "end": {strconv.FormatInt(end.UnixNano(), 10)}, "limit": {"50"}, "direction": {"backward"}})
		if err != nil {
			loki["status"] = "unavailable"
			loki["error"] = "Loki request failed"
		} else {
			loki["status"] = "ok"
			for _, item := range sourceResults(payload) {
				stream, _ := item.(map[string]any)
				values, _ := stream["values"].([]any)
				for _, raw := range values {
					pair, _ := raw.([]any)
					if len(pair) == 2 && len(events) < 50 {
						events = append(events, map[string]any{"timestamp_ns": fmt.Sprint(pair[0]), "labels": stream["stream"], "line": boundText(redactText(fmt.Sprint(pair[1])), 4000)})
					}
				}
			}
		}
	}
	return map[string]any{"ansible": map[string]string{"status": "ok"}, "prometheus": prometheus, "loki": loki}, events
}

func numeric(value any) *float64 {
	if n, ok := value.(float64); ok {
		return &n
	}
	return nil
}
func used(total, available any) *float64 {
	t, a := numeric(total), numeric(available)
	if t == nil || a == nil || *t <= 0 {
		return nil
	}
	v := max(0, min(100, (1 - *a / *t)*100))
	return &v
}
func snapshotHealth(failed, critical int, memory, disk, load, cpus *float64, sources map[string]any) (string, string) {
	prom, _ := sources["prometheus"].(map[string]any)
	loki, _ := sources["loki"].(map[string]any)
	if prom["status"] == "ok" && prom["up"] == false {
		return "unreachable", "Prometheus reports node_exporter down"
	}
	normalized := float64(0)
	if load != nil && cpus != nil && *cpus > 0 {
		normalized = *load / *cpus
	}
	if failed > 0 || critical >= 10 || disk != nil && *disk >= 95 || normalized >= 2 {
		return "critical", "critical resource or service signal"
	}
	if critical > 0 || memory != nil && *memory >= 90 || disk != nil && *disk >= 85 || normalized >= 1 {
		return "warning", "warning resource or service signal"
	}
	if containsAny(fmt.Sprint(prom["status"]), "missing", "unavailable") || containsAny(fmt.Sprint(loki["status"]), "missing", "unavailable") {
		return "degraded", "observability source unavailable"
	}
	return "healthy", "no warning or critical conditions"
}

func ingestCollection(ctx context.Context, pool *pgxpool.Pool, id, inventory, dir string) (int, error) {
	files, err := filepath.Glob(filepath.Join(dir, "node-status", "*.json"))
	if err != nil {
		return 0, err
	}
	count := 0
	for _, file := range files {
		data, e := os.ReadFile(file)
		var payload map[string]any
		if e != nil || json.Unmarshal(data, &payload) != nil {
			continue
		}
		hostname, _ := payload["host"].(string)
		if hostname == "" {
			hostname = strings.TrimSuffix(filepath.Base(file), ".json")
		}
		nodeID := inventory + ":" + hostname
		sources, events := collectSources(ctx, hostname)
		payload["recent_critical_logs"] = events
		cpu, _ := payload["cpu"].(map[string]any)
		mem, _ := payload["memory"].(map[string]any)
		available := mem["available_mb"]
		if available == nil {
			available = mem["free_mb"]
		}
		memory := used(mem["total_mb"], available)
		var disk, load *float64
		mounts, _ := payload["mounts"].([]any)
		for _, item := range mounts {
			mount, _ := item.(map[string]any)
			v := used(mount["size_total"], mount["size_available"])
			if v != nil && (disk == nil || *v > *disk) {
				disk = v
			}
		}
		fields := strings.Fields(fmt.Sprint(cpu["load_average_raw"]))
		if len(fields) > 0 {
			if n, e := strconv.ParseFloat(fields[0], 64); e == nil {
				load = &n
			}
		}
		cpus := numeric(cpu["vcpus"])
		failed, _ := payload["failed_services"].([]any)
		health, reason := snapshotHealth(len(failed), len(events), memory, disk, load, cpus, sources)
		collected := time.Now().UTC()
		if value, e := time.Parse(time.RFC3339, fmt.Sprint(payload["collected_at"])); e == nil {
			collected = value
		}
		address, _ := payload["ansible_host"].(string)
		if address == "" {
			address = hostname
		}
		tx, e := pool.Begin(ctx)
		if e != nil {
			return count, e
		}
		_, e = tx.Exec(ctx, `INSERT INTO nodes(node_id,inventory,hostname,address,groups,enabled,health_status,last_seen_at) VALUES($1,$2,$3,$4,'[]',true,$5,$6) ON CONFLICT(node_id) DO UPDATE SET last_seen_at=$6,health_status=$5,updated_at=now()`, nodeID, inventory, hostname, address, health, collected)
		if e == nil {
			_, e = tx.Exec(ctx, `INSERT INTO node_snapshots(node_id,collection_id,collected_at,cpu_load_1m,cpu_vcpus,memory_used_percent,disk_max_used_percent,failed_service_count,critical_log_count,health_status,health_reason,source_status,payload) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, nodeID, id, collected, load, cpus, memory, disk, len(failed), len(events), health, reason, sources, payload)
		}
		if e == nil {
			e = tx.Commit(ctx)
		} else {
			_ = tx.Rollback(ctx)
		}
		if e != nil {
			return count, e
		}
		count++
	}
	return count, nil
}

func executeCollection(ctx context.Context, pool *pgxpool.Pool, id string) (map[string]any, error) {
	var inventory, group, dir string
	err := pool.QueryRow(ctx, "UPDATE collection_runs SET status='running' WHERE collection_id=$1 AND status='queued' RETURNING inventory,group_name,artifact_dir", id).Scan(&inventory, &group, &dir)
	if err != nil {
		return nil, err
	}
	resultStatus, summary, count := "failed", "Node status collection failed", 0
	inv, e := inventoryPath(inventory)
	if e == nil {
		commandCtx, cancel := context.WithTimeout(ctx, time.Duration(max(1, integerSetting("ANSIBLE_COMMAND_TIMEOUT", 600)))*time.Second)
		inv, e = ansiblePath(commandCtx, inv)
		playbook, e2 := ansiblePath(commandCtx, "playbooks/collect-node-status.yml")
		targetDir, e3 := ansiblePath(commandCtx, dir)
		if e == nil && e2 == nil && e3 == nil {
			vars, _ := json.Marshal(map[string]string{"target_hosts": group, "controller_job_dir": targetDir})
			output, e := ansibleCommand(commandCtx, setting("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook"), "-i", inv, playbook, "-e", string(vars)).CombinedOutput()
			if logErr := os.WriteFile(filepath.Join(dir, "node-status-collect.log"), output, 0600); e == nil && logErr == nil {
				count, e = ingestCollection(commandCtx, pool, id, inventory, dir)
				if e == nil {
					resultStatus = "completed"
					summary = "Node status collection succeeded"
				}
			}
		}
		cancel()
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var item map[string]any
	err = pool.QueryRow(finishCtx, "UPDATE collection_runs SET status=$2,node_count=$3,summary=$4,finished_at=now() WHERE collection_id=$1 RETURNING "+collectionJSON, id, resultStatus, count, summary).Scan(&item)
	return item, err
}

func runCollections(ctx context.Context, pool *pgxpool.Pool, once bool) error {
	if pool == nil {
		return errors.New("Go collection worker requires PostgreSQL")
	}
	lock, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer lock.Release()
	var acquired bool
	if err = lock.QueryRow(ctx, "SELECT pg_try_advisory_lock(7484941)").Scan(&acquired); err != nil {
		return err
	}
	if !acquired {
		return errors.New("another collection worker holds the PostgreSQL advisory lock")
	}
	defer lock.Exec(context.Background(), "SELECT pg_advisory_unlock(7484941)")
	var nextScheduled time.Time
	for {
		runtime := getCollection()
		_, err := pool.Exec(ctx, `INSERT INTO worker_heartbeats(worker_name,status,detail,last_seen_at) VALUES('collection-worker','running','{}',now()) ON CONFLICT(worker_name) DO UPDATE SET status='running',last_seen_at=now(),updated_at=now()`)
		processed := ""
		if err == nil {
			var id string
			err = pool.QueryRow(ctx, "SELECT collection_id FROM collection_runs WHERE status='queued' ORDER BY created_at LIMIT 1").Scan(&id)
			if err == nil {
				_, err = executeCollection(ctx, pool, id)
				processed = id
			}
			if errors.Is(err, pgx.ErrNoRows) {
				err = nil
			}
		}
		if once {
			return err
		}
		if runtime.Enabled && time.Now().After(nextScheduled) && ctx.Err() == nil {
			if e := applyCollectionRetention(ctx, pool, runtime.Retention); e != nil {
				log.Print("collection retention failed")
			}
			for _, entry := range strings.Split(runtime.Targets, ",") {
				inventory, group, found := strings.Cut(strings.TrimSpace(entry), ":")
				inventory = strings.TrimSpace(inventory)
				group = strings.TrimSpace(group)
				if !found {
					group = "all"
				}
				allowed := false
				for _, name := range inventoryNames() {
					if name == inventory {
						allowed = true
						break
					}
				}
				if !allowed || group == "" {
					continue
				}
				item, e := queueCollection(ctx, pool, inventory, group)
				if e == nil {
					_, e = executeCollection(ctx, pool, item["collection_id"].(string))
				}
				if e != nil && ctx.Err() == nil {
					log.Print("scheduled collection failed")
				}
			}
			nextScheduled = time.Now().Add(time.Duration(runtime.Interval) * time.Second)
		}
		detail := map[string]any{"targets": strings.Split(runtime.Targets, ","), "scheduled_enabled": runtime.Enabled, "last_queued_collection": processed, "next_scheduled_in_seconds": max(0, int(time.Until(nextScheduled).Seconds()))}
		_, _ = pool.Exec(ctx, "UPDATE worker_heartbeats SET status='idle',detail=$1,last_seen_at=now(),updated_at=now() WHERE worker_name='collection-worker'", detail)
		if err != nil && ctx.Err() == nil {
			log.Print("collection worker tick failed")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Duration(runtime.Poll) * time.Second):
		}
	}
}

func (a *accounts) serveCollections(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/collections"
	if a.roles == nil || r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return false
	}
	if r.Method != "GET" && !(r.Method == "POST" && r.URL.Path == prefix) {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	ctx := r.Context()
	if r.Method == "POST" {
		var input struct {
			Inventory string `json:"inventory"`
			Group     string `json:"group_name"`
			Async     bool   `json:"async_mode"`
		}
		input.Group = "all"
		input.Async = true
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Group == "" || len(input.Group) > 128 {
			authError(w, 422, "Invalid collection request")
			return true
		}
		allowed := false
		for _, name := range inventoryNames() {
			if input.Inventory == name {
				allowed = true
			}
		}
		if !allowed {
			authError(w, 400, "Inventory is not allowed")
			return true
		}
		if !a.inventoryAccess(w, r, user, input.Inventory, "collect") {
			return true
		}
		item, err := queueCollection(ctx, a.roles, input.Inventory, input.Group)
		if err != nil {
			authError(w, 400, "Collection queue failed")
			return true
		}
		id, _ := item["collection_id"].(string)
		status := 202
		if !input.Async || !enabled("COLLECTION_ASYNC_ENABLED", "true") {
			item, err = executeCollection(ctx, a.roles, id)
			status = 200
		}
		if err != nil {
			authError(w, 503, "Collection failed")
			return true
		}
		detail, _ := json.Marshal(map[string]any{"collection_id": id, "async": status == 202})
		_, _ = a.roles.Exec(ctx, "INSERT INTO activity_logs(username,user_token_hint,source,action,target,prompt,job_id,status,detail,transcript_path) VALUES($1,'','web','observability-collection-request',$2,'','',$3,$4,'')", user, input.Inventory+":"+input.Group, item["status"], string(detail))
		writeJSON(w, status, item)
		return true
	}
	if r.URL.Path == prefix {
		limit := 100
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
			limit = max(1, min(n, 500))
		}
		rows, err := a.roles.Query(ctx, "SELECT "+collectionJSON+" FROM collection_runs ORDER BY created_at DESC LIMIT $1", limit)
		if err != nil {
			authError(w, 503, "Collection storage unavailable")
			return true
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var item map[string]any
			if err = rows.Scan(&item); err != nil {
				break
			}
			items = append(items, item)
		}
		if err != nil || rows.Err() != nil {
			authError(w, 503, "Collection storage unavailable")
			return true
		}
		writeJSON(w, 200, map[string]any{"items": items})
		return true
	}
	id := strings.TrimPrefix(r.URL.Path, prefix+"/")
	if id == "worker/status" {
		var status string
		var seen time.Time
		var detail map[string]any
		if err := a.roles.QueryRow(ctx, "SELECT status,last_seen_at,detail FROM worker_heartbeats WHERE worker_name='collection-worker'").Scan(&status, &seen, &detail); err != nil {
			writeJSON(w, 200, map[string]any{"worker_name": "collection-worker", "status": "unknown", "last_seen_at": nil})
			return true
		}
		if time.Since(seen) > time.Duration(max(60, integerSetting("ANSIBLE_COMMAND_TIMEOUT", 600)+3*getCollection().Poll))*time.Second {
			status = "stale"
		}
		writeJSON(w, 200, map[string]any{"worker_name": "collection-worker", "status": status, "last_seen_at": seen, "detail": detail})
		return true
	}
	var item map[string]any
	if err := a.roles.QueryRow(ctx, "SELECT "+collectionJSON+" FROM collection_runs WHERE collection_id=$1", id).Scan(&item); err != nil {
		authError(w, 404, "Collection not found")
		return true
	}
	nodes, err := readNodes(ctx, a.roles, "", id)
	if err != nil {
		authError(w, 503, "Collection node storage unavailable")
		return true
	}
	item["nodes"] = nodes
	writeJSON(w, 200, item)
	return true
}
