package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strings"
)

var errApprovalRevoked = errors.New("dual approval no longer valid")

func checkApprovers(ctx context.Context, tx pgx.Tx, job string) error {
	var inventory string
	var voters []string
	err := tx.QueryRow(ctx, `SELECT inventory,ARRAY(SELECT actor FROM job_votes WHERE job_id=j.job_id AND revision=j.dual_vote_revision)
	FROM jobs j WHERE job_id=$1 FOR UPDATE`, job).Scan(&inventory, &voters)
	if err != nil {
		return err
	}
	if !requireSecondApproval(inventory) {
		return nil
	}
	if len(voters) != 2 {
		return errApprovalRevoked
	}
	policy := setting("KIKI_INVENTORY_TEAMS", "")
	if policy == "" {
		if err := tx.QueryRow(ctx, "SELECT CASE WHEN enabled THEN teams::text ELSE '' END FROM inventory_policy WHERE singleton FOR SHARE").Scan(&policy); err != nil {
			return err
		}
	}
	for _, actor := range voters {
		var role string
		err := tx.QueryRow(ctx, "SELECT role FROM platform_user_roles WHERE username=$1 FOR SHARE", actor).Scan(&role)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		allowed, valid := teamAllows(policy, actor, inventory, "approve")
		if actor == "development" || actor == "internal-service" || effectivePlatformRole(actor, role) == "viewer" || !valid || !allowed {
			return errApprovalRevoked
		}
	}
	return nil
}

func requireSecondApproval(inventory string) bool {
	for _, v := range strings.Split(setting("KIKI_DUAL_APPROVAL_INVENTORIES", ""), ",") {
		if strings.TrimSpace(v) == inventory && inventory != "" {
			return true
		}
	}
	return false
}

func (a *accounts) voteJob(w http.ResponseWriter, r *http.Request, j jobRecord, actor string) {
	ctx := r.Context()
	dual := requireSecondApproval(j.Inventory)
	if dual && (actor == "internal-service" || actor == "development") {
		authError(w, 403, "개별 사용자 계정으로 승인하세요.")
		return
	}
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		authError(w, 503, "승인 저장소 오류")
		return
	}
	defer tx.Rollback(ctx)
	var count int
	err = tx.QueryRow(ctx, "SELECT 1 FROM jobs WHERE job_id=$1 AND status='DRYRUN_OK' AND updated_at=$2 FOR UPDATE", j.ID, j.Updated).Scan(&count)
	if err != nil {
		authError(w, 409, "작업 상태가 변경되었습니다.")
		return
	}
	tag, err := tx.Exec(ctx, "INSERT INTO job_votes(job_id,revision,actor) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", j.ID, j.Updated, actor)
	if err != nil {
		authError(w, 503, "승인을 기록하지 못했습니다.")
		return
	}
	if tag.RowsAffected() == 0 {
		authError(w, 409, "이미 승인했습니다. 다른 사용자의 승인이 필요합니다.")
		return
	}
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM job_votes WHERE job_id=$1 AND revision=$2", j.ID, j.Updated).Scan(&count); err != nil {
		authError(w, 503, "승인 수 확인 실패")
		return
	}
	pending := dual && count < 2
	if !pending {
		j, err = scanJob(tx.QueryRow(ctx, "UPDATE jobs SET status='APPROVED',updated_at=now(),dual_approved_at=CASE WHEN $2 THEN now() END,dual_vote_revision=CASE WHEN $2 THEN updated_at END WHERE job_id=$1 RETURNING "+jobColumns, j.ID, dual))
		if err != nil {
			authError(w, 409, "작업 상태가 변경되었습니다.")
			return
		}
		if dual && checkApprovers(ctx, tx, j.ID) != nil {
			authError(w, 409, "기존 승인자의 권한을 확인하고 다시 검증하세요.")
			return
		}
	}
	_, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,job_id,status,target) VALUES($1,'job.approve',$2,$3,$4)", actor, j.ID, j.Status, j.Group)
	if err != nil || tx.Commit(ctx) != nil {
		authError(w, 503, "승인 기록 실패")
		return
	}
	if pending {
		writeJSON(w, 202, map[string]string{"status": "DRYRUN_OK", "detail": "첫 승인이 기록됐습니다. 다른 사용자 한 명이 더 승인해야 합니다."})
		return
	}
	writeJSON(w, 200, j)
}

// Event consumers can only instantiate an existing validated template. They
// cannot replace its inventory, inject YAML or approve a generated job.
func (a *accounts) serveTemplateEvent(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.URL.Path != "/api/events/templates" || r.Method != "POST" {
		return false
	}
	if !enabled("PLATFORM_REQUIRE_AUTH", "true") && !enabled("KIKI_DEV_TEMPLATE_EVENTS", "false") {
		authError(w, 403, "인증이 필요한 이벤트입니다.")
		return true
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	var in struct {
		Template string `json:"template_id"`
		Event    string `json:"event_id"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || !inventoryName.MatchString(in.Event) || len(in.Event) > 128 || in.Template == "" {
		authError(w, 422, "Invalid event")
		return true
	}
	ctx := r.Context()
	fail := func() bool { authError(w, 503, "Event storage unavailable"); return true }
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return fail()
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,1))", user+":"+in.Event); err != nil {
		return fail()
	}
	var id, template string
	err = tx.QueryRow(ctx, "SELECT template_id,job_id FROM template_events WHERE owner=$1 AND event_id=$2", user, in.Event).Scan(&template, &id)
	if err == nil {
		if template != in.Template {
			authError(w, 409, "Event already used")
			return true
		}
		writeJSON(w, 200, map[string]string{"job_id": id})
		return true
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fail()
	}
	var tmpl jobTemplate
	if tx.QueryRow(ctx, "SELECT payload FROM job_templates WHERE id=$1 FOR SHARE", in.Template).Scan(&tmpl) != nil {
		authError(w, 404, "Template unavailable")
		return true
	}
	job, err := materializeTemplate(ctx, tx, tmpl)
	if err != nil {
		return fail()
	}
	_, err = tx.Exec(ctx, "INSERT INTO template_events(owner,event_id,template_id,job_id) VALUES($1,$2,$3,$4)", user, in.Event, in.Template, job.ID)
	if err != nil || tx.Commit(ctx) != nil {
		return fail()
	}
	writeJSON(w, 201, map[string]string{"job_id": job.ID})
	return true
}
