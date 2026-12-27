package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io"
	"net/http"
	"strings"
)

type workflowNode struct {
	Retained bool     `json:"retained,omitempty"`
	Retries  int      `json:"retries,omitempty"`
	Attempts []string `json:"attempts,omitempty"`
	Template string   `json:"template"`
	Parent   int      `json:"parent"`         // 0 denotes start; other references are one-based.
	Join     []int    `json:"join,omitempty"` // additional predecessors
	When     string   `json:"when"`
	Job      string   `json:"job,omitempty"`
	State    string   `json:"state,omitempty"`
}
type workflow struct {
	Restart *int           `json:"restart_from,omitempty"`
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Nodes   []workflowNode `json:"nodes"`
}

func (w workflow) valid() bool {
	if strings.TrimSpace(w.Name) == "" || len(w.Name) > 255 || len(w.Nodes) == 0 || len(w.Nodes) > 32 {
		return false
	}
	for i, n := range w.Nodes {
		if n.When == "rollback" {
			if n.Parent < 1 || n.Parent > i || len(n.Join) > 0 || n.Retries != 0 || n.Template == w.Nodes[n.Parent-1].Template || w.Nodes[n.Parent-1].When == "rollback" {
				return false
			}
			for _, prev := range w.Nodes[:i] {
				if prev.When == "rollback" && prev.Parent == n.Parent {
					return false
				}
			}
		}
		if n.Retained || n.Retries < 0 || n.Retries > 3 || len(n.Attempts) != 0 {
			return false
		}
		seen := map[int]bool{n.Parent: true}
		for _, p := range n.Join {
			if n.Parent == 0 || p < 1 || p > i || seen[p] {
				return false
			}
			seen[p] = true
		}
		if n.Job != "" || n.State != "" || n.Template == "" || n.Parent < 0 || n.Parent > i {
			return false
		}
		if n.When != "always" && n.When != "rollback" && (n.Parent == 0 || (n.When != "success" && n.When != "failure")) {
			return false
		}
	}
	return true
}

func (n workflowNode) retryReady() bool {
	if n.Retained {
		return false
	}
	return n.Job != "" && len(n.Attempts) < n.Retries && (n.State == "FAILED" || n.State == "DRYRUN_FAILED" || n.State == "VALIDATION_FAILED")
}

func workflowNext(n workflowNode, nodes []workflowNode) string {
	if n.Parent == 0 {
		return "READY"
	}
	if n.When == "rollback" {
		parent := nodes[n.Parent-1]
		switch parent.State {
		case "FAILED":
			if parent.retryReady() {
				return "WAITING"
			}
			return "READY"
		case "SUCCESS", "SKIPPED", "DRYRUN_FAILED", "VALIDATION_FAILED":
			return "SKIPPED"
		default:
			return "WAITING"
		}
	}
	active, failed := false, false
	for _, p := range append([]int{n.Parent}, n.Join...) {
		switch nodes[p-1].State {
		case "SKIPPED":
			continue
		case "SUCCESS":
			active = true
		case "FAILED", "DRYRUN_FAILED", "VALIDATION_FAILED":
			active, failed = true, true
		default:
			return "WAITING"
		}
	}
	if active && (n.When == "always" || (n.When == "failure" && failed) || (n.When == "success" && !failed)) {
		return "READY"
	}
	return "SKIPPED"
}

// Keep completed inputs to parallel joins fixed at fork time. Never carry
// approval or retry history into a node that must run again.
func (w workflow) restartAt(step int) bool {
	reset := make([]bool, len(w.Nodes)+1)
	for i := range w.Nodes {
		n := &w.Nodes[i]
		replay := i+1 == step || reset[n.Parent]
		for _, p := range n.Join {
			replay = replay || reset[p]
		}
		reset[i+1] = replay
		if n.Job != "" {
			switch n.State {
			case "SUCCESS", "FAILED", "DRYRUN_FAILED", "VALIDATION_FAILED":
			default:
				return false
			}
		}
		if replay {
			if i+1 == step && workflowNext(*n, w.Nodes) != "READY" {
				return false
			}
			n.Job, n.State, n.Attempts, n.Retained = "", "", nil, false
		} else {
			if n.retryReady() {
				return false
			}
			if n.Job == "" {
				if workflowNext(*n, w.Nodes) != "SKIPPED" {
					return false
				}
				n.State = "SKIPPED"
			}
			n.Retained = true
		}
	}
	return true
}

// Advancing only creates drafts. Each job still requires independent validation,
// dry-run and approval. Lock the run so two tabs cannot generate duplicate jobs.
func (a *accounts) serveWorkflows(w http.ResponseWriter, r *http.Request) bool {
	const endpoint = "/api/workflows"
	event := r.URL.Path == "/api/events/workflows" && r.Method == "POST"
	if a.roles == nil || !event && (r.URL.Path != endpoint || (r.Method != "POST" && r.Method != "GET")) {
		return false
	}
	if event && !enabled("PLATFORM_REQUIRE_AUTH", "true") && !enabled("KIKI_DEV_TEMPLATE_EVENTS", "false") {
		authError(w, 403, "인증이 필요한 이벤트입니다.")
		return true
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	ctx := r.Context()
	fail := func() bool { authError(w, 503, "워크플로우 저장소를 확인하세요."); return true }
	if r.Method == "GET" {
		rows, err := a.roles.Query(ctx, `SELECT f.id,f.name,
 (SELECT jsonb_agg(CASE WHEN j.status IS NULL THEN node ELSE jsonb_set(node,'{state}',to_jsonb(j.status)) END ORDER BY pos)
 FROM jsonb_array_elements(f.nodes) WITH ORDINALITY AS n(node,pos)
 LEFT JOIN jobs j ON j.job_id=node->>'job' AND NOT (node @> '{"retained":true}'))
 FROM ops_workflows f WHERE f.owner=$1 ORDER BY updated_at DESC LIMIT 50`, user)
		if err != nil {
			return fail()
		}
		defer rows.Close()
		items := []workflow{}
		for rows.Next() {
			var item workflow
			if rows.Scan(&item.ID, &item.Name, &item.Nodes) != nil {
				return fail()
			}
			for i, n := range item.Nodes {
				if n.retryReady() {
					item.Nodes[i].State = "RETRY_READY"
				}
				if n.Job == "" && n.State != "SKIPPED" {
					item.Nodes[i].State = workflowNext(n, item.Nodes)
				}
			}
			items = append(items, item)
		}
		if rows.Err() != nil {
			return fail()
		}
		writeJSON(w, 200, items)
		return true
	}
	var flow workflow
	var trigger struct {
		Source string `json:"workflow_id"`
		Event  string `json:"event_id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	if event {
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&trigger) != nil || d.Decode(new(any)) != io.EOF || !inventoryName.MatchString(trigger.Event) || len(trigger.Event) > 128 || trigger.Source == "" {
			authError(w, 422, "이벤트 ID와 원본 워크플로우를 확인하세요.")
			return true
		}
	} else if json.NewDecoder(r.Body).Decode(&flow) != nil {
		authError(w, 400, "잘못된 요청입니다.")
		return true
	}
	var policy string
	if event || flow.Restart != nil {
		var e error
		policy, e = a.teamPolicy(r)
		if e != nil {
			return fail()
		}
	}
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return fail()
	}
	defer tx.Rollback(ctx)
	if event {
		if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,2))", user+":"+trigger.Event); err != nil {
			return fail()
		}
		var source, id string
		err = tx.QueryRow(ctx, "SELECT source_id,workflow_id FROM workflow_events WHERE owner=$1 AND event_id=$2", user, trigger.Event).Scan(&source, &id)
		if err == nil {
			if source != trigger.Source {
				authError(w, 409, "이미 사용한 이벤트 ID입니다.")
				return true
			}
			writeJSON(w, 200, map[string]string{"workflow_id": id})
			return true
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fail()
		}
		err = tx.QueryRow(ctx, "SELECT nodes FROM ops_workflows WHERE id=$1 AND owner=$2 FOR SHARE", trigger.Source, user).Scan(&flow.Nodes)
		if errors.Is(err, pgx.ErrNoRows) {
			authError(w, 404, "워크플로우를 찾을 수 없습니다.")
			return true
		}
		if err != nil {
			return fail()
		}
		flow.Name = "이벤트 · " + trigger.Event
		for i := range flow.Nodes {
			n := &flow.Nodes[i]
			n.Job, n.State, n.Attempts = "", "", nil
			n.Retained = false
		}
	}
	create := flow.ID == ""
	if create && flow.Restart != nil {
		authError(w, 422, "원본 워크플로우를 지정하세요.")
		return true
	}
	if create {
		if !flow.valid() {
			authError(w, 422, "이름과 선행 작업, 분기 조건을 확인하세요.")
			return true
		}
		flow.ID, err = randomHex(16)
		if err != nil {
			return fail()
		}
	} else {
		flow.Nodes = nil
		err = tx.QueryRow(ctx, "SELECT name,nodes FROM ops_workflows WHERE id=$1 AND owner=$2 FOR UPDATE", flow.ID, user).Scan(&flow.Name, &flow.Nodes)
		if errors.Is(err, pgx.ErrNoRows) {
			authError(w, 404, "워크플로우를 찾을 수 없습니다.")
			return true
		}
		if err != nil {
			return fail()
		}
	}
	if flow.Restart != nil {
		step := *flow.Restart
		if step < 1 || step > len(flow.Nodes) || flow.Nodes[step-1].Retained || flow.Nodes[step-1].Job == "" {
			authError(w, 422, "실행 기록이 있는 단계를 선택하세요.")
			return true
		}
		source, job := flow.ID, flow.Nodes[step-1].Job
		flow.ID = "resume-" + job
		var existing bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM ops_workflows WHERE id=$1)", flow.ID).Scan(&existing); err != nil {
			return fail()
		}
		if existing {
			authError(w, 409, "이미 재실행 초안이 있습니다. 새 흐름을 확인하세요.")
			return true
		}
		for i, n := range flow.Nodes {
			if !n.Retained && n.Job != "" {
				if err = tx.QueryRow(ctx, "SELECT status FROM jobs WHERE job_id=$1 FOR SHARE", n.Job).Scan(&flow.Nodes[i].State); err != nil {
					return fail()
				}
			}
		}
		if !flow.restartAt(step) {
			authError(w, 409, "실행 중이거나 미완료인 단계가 있습니다. 선행 및 병렬 작업을 확인하세요.")
			return true
		}
		flow.Name = fmt.Sprintf("재실행 · %d번부터 · %s", step, boundText(flow.Name, 60))
		create = true
		if _, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,job_id,status) VALUES($1,'workflow.restart',$2,$3,'draft')", user, source, job); err != nil {
			return fail()
		}
	}
	for i := range flow.Nodes {
		n := &flow.Nodes[i]
		if n.Retained {
			continue
		}
		if n.Job != "" {
			if err = tx.QueryRow(ctx, "SELECT status FROM jobs WHERE job_id=$1 FOR SHARE", n.Job).Scan(&n.State); err != nil {
				return fail()
			}
			if !n.retryReady() {
				continue
			}
			n.Attempts = append(n.Attempts, n.Job)
			n.Job = ""
			n.State = "READY"
			if _, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,job_id,status) VALUES($1,'workflow.retry',$2,$3,'draft')", user, flow.ID, n.Attempts[len(n.Attempts)-1]); err != nil {
				return fail()
			}
		}
		if n.State == "SKIPPED" {
			continue
		}
		if len(n.Attempts) == 0 {
			n.State = workflowNext(*n, flow.Nodes)
		}
		if !create && n.State != "READY" {
			continue
		}
		var tmpl jobTemplate
		err = tx.QueryRow(ctx, "SELECT payload FROM job_templates WHERE id=$1 FOR SHARE", n.Template).Scan(&tmpl)
		if err != nil {
			authError(w, 409, "템플릿이 없거나 사용할 수 없습니다.")
			return true
		}
		if event || flow.Restart != nil {
			if allowed, valid := teamAllows(policy, user, tmpl.Source.Inventory, "validate"); !allowed || !valid {
				authError(w, 403, "워크플로우 대상 권한을 확인하세요.")
				return true
			}
		}
		if n.When == "rollback" {
			parent := flow.Nodes[n.Parent-1]
			var inv, group string
			if parent.Job != "" {
				err = tx.QueryRow(ctx, "SELECT inventory,group_name FROM jobs WHERE job_id=$1 FOR SHARE", parent.Job).Scan(&inv, &group)
			} else {
				err = tx.QueryRow(ctx, "SELECT inventory,group_name FROM job_templates WHERE id=$1 FOR SHARE", parent.Template).Scan(&inv, &group)
			}
			if err != nil || inv != tmpl.Source.Inventory || group != tmpl.Source.Group {
				authError(w, 409, "롤백은 선행 작업과 같은 인벤토리 및 그룹에서만 가능합니다.")
				return true
			}
		}
		if n.State == "READY" {
			j, err := materializeTemplate(ctx, tx, tmpl)
			if err != nil {
				return fail()
			}
			n.Job, n.State = j.ID, j.Status
			if n.When == "rollback" {
				if _, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,job_id,status) VALUES($1,'workflow.rollback',$2,$3,'GENERATED')", user, flow.Nodes[n.Parent-1].Job, j.ID); err != nil {
					return fail()
				}
			}
		}
	}
	if create {
		_, err = tx.Exec(ctx, "INSERT INTO ops_workflows(id,owner,name,nodes) VALUES($1,$2,$3,$4)", flow.ID, user, flow.Name, flow.Nodes)
	} else {
		_, err = tx.Exec(ctx, "UPDATE ops_workflows SET nodes=$2,updated_at=now() WHERE id=$1", flow.ID, flow.Nodes)
	}
	if err != nil {
		return fail()
	}
	if event {
		if _, err = tx.Exec(ctx, "INSERT INTO workflow_events(owner,event_id,source_id,workflow_id) VALUES($1,$2,$3,$4)", user, trigger.Event, trigger.Source, flow.ID); err != nil {
			return fail()
		}
		if _, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,status) VALUES($1,'workflow.event',$2,'draft')", user, flow.ID); err != nil {
			return fail()
		}
	}
	_, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,status) VALUES($1,'workflow.advance',$2,'ok')", user, flow.ID)
	if err != nil || tx.Commit(ctx) != nil {
		return fail()
	}
	if event {
		writeJSON(w, 201, map[string]string{"workflow_id": flow.ID})
		return true
	}
	writeJSON(w, 200, flow)
	return true
}
