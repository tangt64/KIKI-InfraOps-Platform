package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

// Recovery never executes a model response. Only an existing template matching
// the original target may enter the normal draft and approval pipeline.
func (a *accounts) serveRecovery(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.Method != "POST" || r.URL.Path != "/api/autonomy/incidents/recovery" {
		return false
	}
	actor, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	var in struct {
		Incident string `json:"incident_id"`
		Template string `json:"template_id"`
		Rollback string `json:"rollback_template_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.Incident == "" || in.Template == "" {
		authError(w, 422, "진단과 템플릿을 선택하세요.")
		return true
	}
	ctx := r.Context()
	policy, policyErr := a.teamPolicy(r)
	if policyErr != nil {
		authError(w, 503, "팀 권한을 확인할 수 없습니다.")
		return true
	}
	fail := func() bool { authError(w, 503, "복구 초안을 저장하지 못했습니다."); return true }
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return fail()
	}
	defer tx.Rollback(ctx)
	var inventory, group, existing, selected string
	var signals map[string]int
	err = tx.QueryRow(ctx, `SELECT j.inventory,j.group_name,coalesce(i.recovery_job,''),coalesce(i.template_id,''),i.signals
 FROM incident_recoveries i JOIN jobs j ON j.job_id=i.source_job
 WHERE i.incident_id=$1 AND i.owner=$2 FOR UPDATE OF i`, in.Incident, actor).Scan(&inventory, &group, &existing, &selected, &signals)
	if err != nil {
		authError(w, 404, "진단을 찾을 수 없습니다.")
		return true
	}
	if allowed, valid := teamAllows(policy, actor, inventory, "validate"); !allowed || !valid {
		authError(w, 403, "대상 검증 권한이 필요합니다.")
		return true
	}
	if existing != "" {
		var rollback string
		if err = tx.QueryRow(ctx, "SELECT coalesce((SELECT nodes->1->>'template' FROM ops_workflows WHERE owner=$1 AND id=$2),'')", actor, "recovery-"+existing).Scan(&rollback); err != nil {
			return fail()
		}
		if selected != in.Template || rollback != in.Rollback {
			authError(w, 409, "이미 다른 초안이 연결되어 있습니다.")
			return true
		}
		writeJSON(w, 200, map[string]string{"job_id": existing})
		return true
	}
	var t jobTemplate
	if strings.HasPrefix(in.Template, "check:") {
		var valid bool
		t, valid = diagnosticTemplate(in.Template, inventory, group, signals)
		if !valid || in.Rollback != "" {
			authError(w, 409, "확인된 징후의 점검만 선택할 수 있으며 롤백은 필요하지 않습니다.")
			return true
		}
	} else {
		err = tx.QueryRow(ctx, "SELECT payload FROM job_templates WHERE id=$1 AND inventory=$2 AND group_name=$3 FOR SHARE", in.Template, inventory, group).Scan(&t)
	}
	if err != nil || t.Source.Inventory != inventory || t.Source.Group != group {
		authError(w, 409, "같은 대상의 템플릿만 사용할 수 있습니다.")
		return true
	}
	if in.Rollback != "" {
		var rb jobTemplate
		err = tx.QueryRow(ctx, "SELECT payload FROM job_templates WHERE id=$1 AND inventory=$2 AND group_name=$3 FOR SHARE", in.Rollback, inventory, group).Scan(&rb)
		if err != nil || in.Rollback == in.Template || rb.Source.Inventory != inventory || rb.Source.Group != group {
			authError(w, 409, "같은 대상의 별도 롤백 템플릿을 선택하세요.")
			return true
		}
	}
	job, err := materializeTemplate(ctx, tx, t)
	if err != nil {
		return fail()
	}
	if in.Rollback != "" {
		nodes := []workflowNode{{Template: in.Template, When: "always", Job: job.ID, State: job.Status}, {Template: in.Rollback, When: "rollback", Parent: 1, State: "WAITING"}}
		if _, err = tx.Exec(ctx, "INSERT INTO ops_workflows(id,owner,name,nodes) VALUES($1,$2,$3,$4)", "recovery-"+job.ID, actor, "장애 복구 · "+in.Incident, nodes); err != nil {
			return fail()
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE incident_recoveries SET recovery_job=$2,template_id=$3 WHERE incident_id=$1", in.Incident, job.ID, in.Template); err != nil {
		return fail()
	}
	_, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,job_id,status) VALUES($1,'incident.recovery',$2,$3,'GENERATED')", actor, in.Incident, job.ID)
	if err != nil || tx.Commit(ctx) != nil {
		return fail()
	}
	writeJSON(w, 201, map[string]string{"job_id": job.ID})
	return true
}
