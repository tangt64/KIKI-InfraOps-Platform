package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"gopkg.in/yaml.v3"
)

type inventoryEntry struct {
	Variables map[string]any
	Groups    map[string]bool
}

func collectInventoryHosts(group map[string]any, ancestors []string, entries map[string]inventoryEntry) {
	hosts, _ := group["hosts"].(map[string]any)
	for hostname, value := range hosts {
		vars, _ := value.(map[string]any)
		entry, ok := entries[hostname]
		if !ok {
			entry = inventoryEntry{Variables: map[string]any{}, Groups: map[string]bool{}}
		}
		entry.Variables = mergeVars(entry.Variables, vars)
		for _, name := range ancestors {
			entry.Groups[name] = true
		}
		entries[hostname] = entry
	}
	children, _ := group["children"].(map[string]any)
	names := []string{}
	for name := range children {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		child, _ := children[name].(map[string]any)
		collectInventoryHosts(child, append(append([]string{}, ancestors...), name), entries)
	}
}

func syncInventory(ctx context.Context, pool *pgxpool.Pool, name string) (int, error) {
	if !inventoryName.MatchString(name) || name == "." || name == ".." {
		return 0, os.ErrInvalid
	}
	filename, err := inventoryPath(name)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return 0, err
	}
	var document map[string]any
	if err = yaml.Unmarshal(data, &document); err != nil {
		return 0, err
	}
	root, _ := document["all"].(map[string]any)
	rootVars, _ := root["vars"].(map[string]any)
	entries := map[string]inventoryEntry{}
	collectInventoryHosts(root, nil, entries)
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	ids := []string{}
	for hostname, entry := range entries {
		vars := mergeVars(rootVars, entry.Variables)
		address := hostname
		if value := vars["ansible_host"]; value != nil && value != "" {
			address = fmt.Sprint(value)
		}
		enabled := true
		if value, ok := vars["monitoring_enabled"]; ok {
			switch v := value.(type) {
			case bool:
				enabled = v
			case nil:
				enabled = false
			case string:
				enabled = v != ""
			case int:
				enabled = v != 0
			}
		}
		groups := []string{}
		for group := range entry.Groups {
			groups = append(groups, group)
		}
		sort.Strings(groups)
		id := name + ":" + hostname
		ids = append(ids, id)
		if _, err = tx.Exec(ctx, `INSERT INTO nodes(node_id,inventory,hostname,address,groups,enabled,health_status)
   VALUES($1,$2,$3,$4,$5,$6,'unknown') ON CONFLICT(node_id) DO UPDATE SET address=EXCLUDED.address,groups=EXCLUDED.groups,enabled=EXCLUDED.enabled,updated_at=now()`, id, name, hostname, address, groups, enabled); err != nil {
			return 0, err
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE nodes SET enabled=false,updated_at=now() WHERE inventory=$1 AND NOT(node_id=ANY($2::text[]))", name, ids); err != nil {
		return 0, err
	}
	return len(ids), tx.Commit(ctx)
}

const snapJSON = `json_build_object('id',s.id,'node_id',s.node_id,'collection_id',s.collection_id,'collected_at',s.collected_at,
 'cpu_load_1m',s.cpu_load_1m,'cpu_vcpus',s.cpu_vcpus,'memory_used_percent',s.memory_used_percent,'disk_max_used_percent',s.disk_max_used_percent,
 'failed_service_count',s.failed_service_count,'critical_log_count',s.critical_log_count,'health_status',s.health_status,'health_reason',s.health_reason,'source_status',s.source_status,'payload',s.payload)`

func readSnapshots(ctx context.Context, pool *pgxpool.Pool, id string, limit int) ([]map[string]any, error) {
	rows, err := pool.Query(ctx, "SELECT "+snapJSON+" FROM node_snapshots s WHERE s.node_id=$1 ORDER BY s.collected_at DESC LIMIT $2", id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var item map[string]any
		if err = rows.Scan(&item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (a *accounts) serveNodes(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/nodes"
	if a.roles == nil || r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/")
	list := r.Method == "GET" && r.URL.Path == prefix
	sync := r.Method == "POST" && r.URL.Path == prefix+"/sync"
	detail := r.Method == "GET" && r.URL.Path != prefix && len(parts) == 1
	snapshots := r.Method == "GET" && len(parts) == 2 && parts[1] == "snapshots"
	if !list && !sync && !detail && !snapshots {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	ctx := r.Context()
	if sync {
		total := 0
		for _, name := range inventoryNames() {
			n, err := syncInventory(ctx, a.roles, name)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				authError(w, 500, "Inventory synchronization failed")
				return true
			}
			total += n
		}
		data, _ := json.Marshal(map[string]int{"node_count": total})
		if _, err := a.roles.Exec(ctx, "INSERT INTO activity_logs(username,user_token_hint,source,action,target,prompt,job_id,status,detail,transcript_path) VALUES($1,'','web','observability-inventory-sync','all','','','completed',$2,'')", user, string(data)); err != nil {
			authError(w, 503, "Audit storage unavailable")
			return true
		}
		writeJSON(w, 200, map[string]any{"ok": true, "node_count": total})
		return true
	}
	id := ""
	if !list {
		id = parts[0]
	}
	items, err := readNodes(ctx, a.roles, id, "")
	if err != nil {
		authError(w, 503, "Node storage unavailable")
		return true
	}
	if list {
		writeJSON(w, 200, map[string]any{"items": items})
		return true
	}
	if len(items) == 0 {
		authError(w, 404, "Node not found")
		return true
	}
	limit := 50
	if snapshots {
		limit = 100
		if parsed, e := strconv.Atoi(r.URL.Query().Get("limit")); e == nil {
			limit = parsed
		}
	}
	records, err := readSnapshots(ctx, a.roles, id, max(1, min(500, limit)))
	if err != nil {
		authError(w, 503, "Snapshot storage unavailable")
		return true
	}
	if snapshots {
		writeJSON(w, 200, map[string]any{"items": records})
		return true
	}
	analyses, err := a.roles.Query(ctx, `SELECT json_build_object('analysis_id',analysis_id,'snapshot_id',snapshot_id,'model',model,'status',status,'summary',summary,'evidence',evidence,'created_at',created_at) FROM analysis_runs WHERE node_id=$1 ORDER BY created_at DESC LIMIT 20`, id)
	if err != nil {
		authError(w, 503, "Analysis storage unavailable")
		return true
	}
	defer analyses.Close()
	results := []map[string]any{}
	for analyses.Next() {
		var item map[string]any
		if err = analyses.Scan(&item); err != nil {
			break
		}
		results = append(results, item)
	}
	if err != nil || analyses.Err() != nil {
		authError(w, 503, "Analysis storage unavailable")
		return true
	}
	items[0]["snapshots"] = records
	items[0]["analyses"] = results
	writeJSON(w, 200, items[0])
	return true
}

func readNodes(ctx context.Context, pool *pgxpool.Pool, id, collection string) ([]map[string]any, error) {
	stale, err := strconv.Atoi(setting("NODE_STALE_MINUTES", "15"))
	if err != nil {
		stale = 15
	}
	query := `SELECT n.node_id,n.inventory,n.hostname,n.address,n.groups,n.enabled,n.health_status,n.last_seen_at,
 CASE WHEN s.id IS NULL THEN NULL ELSE ` + snapJSON + ` END FROM nodes n LEFT JOIN LATERAL
 (SELECT * FROM node_snapshots WHERE node_id=n.node_id ORDER BY collected_at DESC LIMIT 1) s ON true
 WHERE ($1='' OR n.node_id=$1) AND ($2='' OR s.collection_id=$2) ORDER BY n.inventory,n.hostname`
	rows, err := pool.Query(ctx, query, id, collection)
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for rows.Next() {
		var nodeID, inventory, hostname, address, health string
		var groups []string
		var enabled bool
		var seen *time.Time
		var latest map[string]any
		if err = rows.Scan(&nodeID, &inventory, &hostname, &address, &groups, &enabled, &health, &seen, &latest); err != nil {
			break
		}
		if seen != nil && time.Since(*seen) > time.Duration(max(1, stale))*time.Minute {
			health = "stale"
		}
		if groups == nil {
			groups = []string{}
		}
		items = append(items, map[string]any{"node_id": nodeID, "inventory": inventory, "hostname": hostname, "address": address, "groups": groups, "enabled": enabled, "health_status": health, "last_seen_at": seen, "latest_snapshot": latest})
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	return items, rows.Err()
}
