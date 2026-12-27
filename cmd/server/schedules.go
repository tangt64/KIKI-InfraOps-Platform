package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/robfig/cron/v3"
	"log"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var scheduleParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func nextCalendar(expr, zone string, after time.Time) (time.Time, error) {
	if len(expr) > 128 || len(zone) > 80 || zone == "" || zone == "Local" || len(strings.Fields(expr)) != 5 {
		return time.Time{}, errors.New("invalid cron")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.Time{}, err
	}
	spec, err := scheduleParser.Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	next := spec.Next(after.In(loc))
	if next.IsZero() {
		return next, errors.New("no matching date")
	}
	return next.UTC(), nil
}

func (a *accounts) serveSchedules(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/job-schedules"
	path := r.URL.Path
	if a.roles == nil || path != prefix && !strings.HasPrefix(path, prefix+"/") {
		return false
	}
	if !(path == prefix && (r.Method == "GET" || r.Method == "POST") || strings.HasPrefix(path, prefix+"/") && (r.Method == "DELETE" || r.Method == "PATCH")) {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	ctx := r.Context()
	switch r.Method {
	case "GET":
		if r.URL.Query().Has("month") {
			return a.scheduleCalendar(w, r)
		}
		rows, err := a.roles.Query(ctx, `SELECT json_build_object('id',s.id,'template_id',s.template_id,'name',t.name,'next_run',s.next_run,'interval_seconds',s.interval_seconds,'enabled',s.enabled,'last_job_id',s.last_job_id,'last_error',s.last_error,'cron',s.expression,'timezone',s.timezone) FROM job_schedules s JOIN job_templates t ON t.id=s.template_id ORDER BY s.next_run`)
		if err != nil {
			authError(w, 503, "Schedule storage unavailable")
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
			authError(w, 503, "Schedule storage unavailable")
			return true
		}
		var active bool
		if err := a.roles.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM scheduler_health WHERE heartbeat>now()-interval '30 seconds')").Scan(&active); err != nil {
			authError(w, 503, "Schedule health unavailable")
			return true
		}
		writeJSON(w, 200, map[string]any{"items": items, "scheduler_active": active})
	case "PATCH":
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || in.Enabled == nil {
			authError(w, 422, "예약 상태를 지정하세요.")
			return true
		}
		tag, err := a.roles.Exec(ctx, `UPDATE job_schedules SET enabled=$4,last_error='' WHERE id=$1 AND (owner=$2 OR $3)
 AND (enabled OR interval_seconds>0 OR expression<>'' OR last_job_id='')`, strings.TrimPrefix(path, prefix+"/"), user, user == "development" || user == "internal-service" || a.role(ctx, user) == "admin", *in.Enabled)
		if err != nil {
			authError(w, 503, "예약 저장 실패")
			return true
		}
		if tag.RowsAffected() != 1 {
			authError(w, 409, "변경 가능한 예약이 아닙니다.")
			return true
		}
		writeJSON(w, 200, map[string]bool{"enabled": *in.Enabled})
	case "POST":
		var input struct {
			TemplateID string    `json:"template_id"`
			NextRun    time.Time `json:"next_run"`
			Interval   int       `json:"interval_seconds"`
			Expression string    `json:"cron"`
			Zone       string    `json:"timezone"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.TemplateID == "" || input.NextRun.IsZero() || input.NextRun.Before(time.Now().Add(-time.Minute)) || input.Interval < 0 || input.Interval > 31536000 || input.Interval > 0 && input.Interval < 60 {
			authError(w, 422, "Invalid schedule")
			return true
		}
		if input.Zone == "" {
			input.Zone = "UTC"
		}
		if input.Expression != "" {
			next, err := nextCalendar(input.Expression, input.Zone, input.NextRun.Add(-time.Nanosecond))
			if err != nil || input.Interval != 0 {
				authError(w, 422, "Cron 표현식과 시간대를 확인하세요.")
				return true
			}
			input.NextRun = next
		}
		id, err := randomHex(16)
		if err != nil {
			authError(w, 500, "Schedule creation failed")
			return true
		}
		result, err := a.roles.Exec(ctx, `INSERT INTO job_schedules(id,template_id,owner,next_run,interval_seconds,enabled,expression,timezone)
   SELECT $1,id,$2,$3,$4,true,$6,$7 FROM job_templates WHERE id=$5`, id, user, input.NextRun, input.Interval, input.TemplateID, input.Expression, input.Zone)
		if err != nil {
			authError(w, 503, "Schedule storage unavailable")
			return true
		}
		if result.RowsAffected() != 1 {
			authError(w, 404, "Template not found")
			return true
		}
		writeJSON(w, 201, map[string]string{"id": id})
	case "DELETE":
		result, err := a.roles.Exec(ctx, "DELETE FROM job_schedules WHERE id=$1 AND (owner=$2 OR $3)", strings.TrimPrefix(path, prefix+"/"), user, user == "development" || user == "internal-service" || a.role(ctx, user) == "admin")
		if err != nil {
			authError(w, 503, "Schedule storage unavailable")
			return true
		}
		if result.RowsAffected() != 1 {
			authError(w, 404, "Schedule not found")
			return true
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
	return true
}

func scheduleTick(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	var interval int
	var template jobTemplate
	var payload json.RawMessage
	var due, now time.Time
	var expression, zone string
	err = tx.QueryRow(ctx, `SELECT s.id,s.interval_seconds,t.payload,s.expression,s.timezone,s.next_run,now() FROM job_schedules s JOIN job_templates t ON t.id=s.template_id
 WHERE s.enabled AND s.next_run<=now() ORDER BY s.next_run LIMIT 1 FOR UPDATE OF s SKIP LOCKED`).Scan(&id, &interval, &payload, &expression, &zone, &due, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var next *time.Time
	pause := func(reason string) error {
		if _, e := tx.Exec(ctx, "UPDATE job_schedules SET enabled=false,last_error=$2 WHERE id=$1", id, reason); e != nil {
			return e
		}
		return scheduleNotice(ctx, tx, id, "PAUSED")
	}
	if json.Unmarshal(payload, &template) != nil || len(template.Files) == 0 {
		return pause("템플릿을 확인하세요.")
	}
	if expression != "" {
		date, err := nextCalendar(expression, zone, now)
		if err != nil {
			return pause("예약 표현식과 시간대를 확인하세요.")
		}
		next = &date
	} else if interval > 0 {
		period := time.Duration(interval) * time.Second
		date := now.Add(period - now.Sub(due)%period)
		next = &date
	}
	sub, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	job, err := materializeTemplate(ctx, sub, template)
	if err != nil {
		if e := sub.Rollback(ctx); e != nil {
			return e
		}
		return pause("초안 생성 실패 · 템플릿과 저장소를 확인한 후 재개하세요.")
	}
	if err = sub.Commit(ctx); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE job_schedules SET enabled=interval_seconds>0 OR expression<>'',next_run=coalesce($3::timestamptz,CASE WHEN interval_seconds>0 THEN now()+make_interval(secs=>interval_seconds) ELSE next_run END),last_job_id=$2,last_error='' WHERE id=$1`, id, job.ID, next); err != nil {
		return err
	}
	return scheduleNotice(ctx, tx, job.ID, "GENERATED")
}

func runScheduler(ctx context.Context, pool *pgxpool.Pool, once bool) error {
	if pool == nil {
		return errors.New("Go scheduler requires PostgreSQL")
	}
	for {
		err := scheduleTick(ctx, pool)
		if once {
			return err
		}
		if err == nil {
			_, err = pool.Exec(ctx, "INSERT INTO scheduler_health(singleton,heartbeat) VALUES(true,clock_timestamp()) ON CONFLICT(singleton) DO UPDATE SET heartbeat=excluded.heartbeat")
		}
		if err != nil && ctx.Err() == nil {
			log.Print("schedule tick failed")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Second):
		}
	}
}
