package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func displayValue(value any) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprint(value)
}
func percentValue(value any) string {
	if value == nil {
		return "-"
	}
	if n, ok := value.(float64); ok {
		return fmt.Sprintf("%.1f%%", n)
	}
	return fmt.Sprint(value)
}
func jsonText(value any) string {
	encoded, _ := json.MarshalIndent(value, "", "  ")
	return string(encoded)
}
func joinValues(value any) string {
	switch list := value.(type) {
	case []string:
		return strings.Join(list, ", ")
	case []any:
		parts := []string{}
		for _, item := range list {
			parts = append(parts, fmt.Sprint(item))
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

func convertNodePage(body, name string) string {
	replacements := []string{
		"{{ grafana_url }}", "{{.GrafanaURL}}",
		"{% else %}", "{{else}}", "{% endfor %}", "{{end}}", "{% endif %}", "{{end}}",
	}
	if name == "nodes" {
		replacements = append(replacements,
			"{{ worker.status }}", "{{.Worker.status}}", `{{ worker.last_seen_at or "-" }}`, "{{display .Worker.last_seen_at}}",
			"{% for inventory in inventories %}", "{{range .Inventories}}", "{{ inventory }}", "{{.}}",
			"{% for node in nodes %}", "{{range .Nodes}}", "{% set snapshot = node.latest_snapshot %}", "{{$snapshot := .latest_snapshot}}",
			"{{ node.node_id | urlencode }}", "{{.node_id | urlquery}}", "{{ node.node_id }}", "{{.node_id}}", "{{ node.hostname }}", "{{.hostname}}", "{{ node.inventory }}", "{{.inventory}}", "{{ node.address }}", "{{.address}}", "{{ node.health_status }}", "{{.health_status}}",
			`{{ node.last_seen_at or "-" }}`, "{{display .last_seen_at}}",
			`{{ snapshot.cpu_load_1m if snapshot and snapshot.cpu_load_1m is not none else "-" }}`, "{{display $snapshot.cpu_load_1m}}",
			`{{ "%.1f%%"|format(snapshot.memory_used_percent) if snapshot and snapshot.memory_used_percent is not none else "-" }}`, "{{percent $snapshot.memory_used_percent}}",
			`{{ "%.1f%%"|format(snapshot.disk_max_used_percent) if snapshot and snapshot.disk_max_used_percent is not none else "-" }}`, "{{percent $snapshot.disk_max_used_percent}}",
			`{{ snapshot.failed_service_count if snapshot else "-" }}`, "{{display $snapshot.failed_service_count}}",
			"{% if not can_manage_nodes %}", "{{if not $.CanManage}}", "{% if not can_operate %}", "{{if not $.CanRun}}", `{{ 'true' if can_operate else 'false' }}`, "{{.CanRun}}",
			"{% for item in collections %}", "{{range .Collections}}", "{{ item.collection_id }}", "{{.collection_id}}", "{{ item.inventory }}", "{{.inventory}}", "{{ item.group_name }}", "{{.group_name}}", "{{ item.status }}", "{{.status}}", "{{ item.node_count }}", "{{.node_count}}", "{{ item.started_at }}", "{{.started_at}}", `{{ item.finished_at or "-" }}`, "{{display .finished_at}}")
		for _, key := range []string{"total", "healthy", "warning", "critical", "degraded", "unreachable", "stale", "unknown"} {
			replacements = append(replacements, "{{ summary."+key+" }}", "{{.Summary."+key+"}}")
		}
	} else {
		replacements = append(replacements,
			"{{ node.hostname }}", "{{.Node.hostname}}", "{{ node.inventory }}", "{{.Node.inventory}}", "{{ node.address }}", "{{.Node.address}}", `{{ node.groups | join(", ") }}`, "{{joinValues .Node.groups}}", "{{ node.health_status }}", "{{.Node.health_status}}", `{{ node.last_seen_at or "-" }}`, "{{display .Node.last_seen_at}}",
			"{% if node.latest_snapshot %}", "{{if .Node.latest_snapshot}}", "{{ node.latest_snapshot.source_status | tojson(indent=2) }}", "{{jsonText .Node.latest_snapshot.source_status}}", "{{ node.latest_snapshot.health_reason }}", "{{.Node.latest_snapshot.health_reason}}",
			"{% for item in snapshots %}", "{{range .Snapshots}}", "{% for item in analyses %}", "{{range .Analyses}}", "{{ item.collected_at }}", "{{.collected_at}}", "{{ item.health_status }}", "{{.health_status}}", `{{ item.cpu_load_1m if item.cpu_load_1m is not none else "-" }}`, "{{display .cpu_load_1m}}", `{{ "%.1f%%"|format(item.memory_used_percent) if item.memory_used_percent is not none else "-" }}`, "{{percent .memory_used_percent}}", `{{ "%.1f%%"|format(item.disk_max_used_percent) if item.disk_max_used_percent is not none else "-" }}`, "{{percent .disk_max_used_percent}}",
			"{{ item.failed_service_count }}", "{{.failed_service_count}}", "{{ item.critical_log_count }}", "{{.critical_log_count}}", "{{ item.created_at }}", "{{.created_at}}", "{{ item.model }}", "{{.model}}", "{{ item.status }}", "{{.status}}", "{{ item.summary }}", "{{.summary}}")
	}
	return strings.NewReplacer(replacements...).Replace(body)
}

// Share the existing native node API's projection so the page and API agree.
type nodePageResponse struct {
	header http.Header
	body   strings.Builder
	status int
}

func (w *nodePageResponse) Header() http.Header            { return w.header }
func (w *nodePageResponse) WriteHeader(status int)         { w.status = status }
func (w *nodePageResponse) Write(data []byte) (int, error) { return w.body.Write(data) }

func (a *accounts) fillNodePage(r *http.Request, data *pageData, name string) error {
	data.GrafanaURL = setting("GRAFANA_URL", "http://127.0.0.1:3000")
	request := r.Clone(r.Context())
	request.URL.Path = "/api" + r.URL.Path
	response := &nodePageResponse{header: make(http.Header), status: 200}
	if !a.serveNodes(response, request) || response.status != 200 {
		return fmt.Errorf("Node query failed")
	}
	if name == "node_detail" {
		if err := json.Unmarshal([]byte(response.body.String()), &data.Node); err != nil {
			return err
		}
		id, _ := data.Node["node_id"].(string)
		snapshots, err := readSnapshots(r.Context(), a.roles, id, 100)
		if err != nil {
			return err
		}
		data.Snapshots = snapshots
		rows, err := a.roles.Query(r.Context(), `SELECT json_build_object('created_at',created_at,'model',model,'status',status,'summary',summary) FROM analysis_runs WHERE node_id=$1 ORDER BY created_at DESC LIMIT 50`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row map[string]any
			if err := rows.Scan(&row); err != nil {
				return err
			}
			data.Analyses = append(data.Analyses, row)
		}
		return rows.Err()
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(response.body.String()), &list); err != nil {
		return err
	}
	data.Nodes = list.Items
	data.Summary = map[string]int{"total": len(data.Nodes)}
	for _, node := range data.Nodes {
		status, _ := node["health_status"].(string)
		data.Summary[status]++
		if node["latest_snapshot"] == nil {
			node["latest_snapshot"] = map[string]any{}
		}
	}
	data.Worker = map[string]any{"status": "unknown", "last_seen_at": nil}
	var status string
	var seen time.Time
	if a.roles.QueryRow(r.Context(), "SELECT status,last_seen_at FROM worker_heartbeats WHERE worker_name='collection-worker'").Scan(&status, &seen) == nil {
		if time.Since(seen) > 615*time.Second {
			status = "stale"
		}
		data.Worker = map[string]any{"status": status, "last_seen_at": seen.UTC()}
	}
	rows, err := a.roles.Query(r.Context(), `SELECT json_build_object('collection_id',collection_id,'inventory',inventory,'group_name',group_name,'status',status,'node_count',node_count,'started_at',started_at,'finished_at',finished_at) FROM collection_runs ORDER BY created_at DESC LIMIT 20`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row map[string]any
		if err := rows.Scan(&row); err != nil {
			return err
		}
		data.Collections = append(data.Collections, row)
	}
	return rows.Err()
}
