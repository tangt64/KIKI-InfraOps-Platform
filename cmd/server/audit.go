package main

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func auditCell(value string) string {
	value = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(value)
	clean := strings.TrimLeftFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '\ufeff' })
	if clean != "" && strings.ContainsAny(clean[:1], "=+-@") {
		return "'" + value
	}
	return value
}

func (a *accounts) serveAudit(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.URL.Path != "/api/settings/audit" || r.Method != "GET" {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	user, ok := a.authorize(w, r, true)
	if !ok {
		return true
	}
	if user == "internal-service" {
		authError(w, 403, "관리자 로그인이 필요합니다.")
		return true
	}
	q := r.URL.Query()
	export := q.Get("format") == "csv"
	limit := 50
	if export {
		limit = 5000
	}
	var before int64
	invalid := func() bool { authError(w, 422, "조회 조건을 확인하세요."); return true }
	if q.Has("before") {
		n, e := strconv.ParseInt(q.Get("before"), 10, 32)
		if e != nil || n <= 0 {
			return invalid()
		}
		before = n
	}
	var dates [2]*time.Time
	for i, k := range []string{"from", "until"} {
		if q.Get(k) != "" {
			d, e := time.Parse(time.RFC3339, q.Get(k))
			if e != nil {
				return invalid()
			}
			dates[i] = &d
		}
	}
	if dates[0] != nil && dates[1] != nil && !dates[0].Before(*dates[1]) {
		return invalid()
	}
	for _, key := range []string{"username", "action", "status", "job_id", "target"} {
		if len(q.Get(key)) > 512 || strings.ContainsRune(q.Get(key), 0) {
			return invalid()
		}
	}
	ctx := r.Context()
	fail := func() bool { authError(w, 503, "감사 기록을 조회하지 못했습니다."); return true }
	rows, err := a.roles.Query(ctx, `SELECT id,created_at,username,action,target,job_id,status FROM activity_logs
 WHERE ($1::bigint=0 OR id<$1) AND ($2::timestamptz IS NULL OR created_at>=$2)
 AND ($3::timestamptz IS NULL OR created_at<$3)
 AND ($4::text='' OR username=$4) AND ($5::text='' OR action=$5)
 AND ($6::text='' OR status=$6) AND ($7::text='' OR job_id=$7)
 AND ($8::text='' OR target=$8) ORDER BY id DESC LIMIT $9`, before, dates[0], dates[1], q.Get("username"), q.Get("action"), q.Get("status"), q.Get("job_id"), q.Get("target"), limit+1)
	if err != nil {
		return fail()
	}
	defer rows.Close()
	columns := []string{"id", "created_at", "username", "action", "target", "job_id", "status"}
	items := []map[string]string{}
	next := ""
	for rows.Next() {
		if len(items) == limit {
			next = items[limit-1]["id"]
			break
		}
		var id int64
		var at time.Time
		var actor, action, target, job, status string
		if rows.Scan(&id, &at, &actor, &action, &target, &job, &status) != nil {
			return fail()
		}
		item := map[string]string{}
		for i, v := range []string{strconv.FormatInt(id, 10), at.UTC().Format(time.RFC3339Nano), actor, action, target, job, status} {
			item[columns[i]] = redactText(v)
		}
		items = append(items, item)
	}
	rows.Close()
	if rows.Err() != nil {
		return fail()
	}
	if !export {
		writeJSON(w, 200, map[string]any{"items": items, "next": next})
		return true
	}
	if next != "" {
		authError(w, 422, "5,000건을 초과했습니다. 기간이나 조건을 좁혀 주세요.")
		return true
	}
	var buf bytes.Buffer
	buf.WriteString("\ufeff")
	out := csv.NewWriter(&buf)
	out.UseCRLF = true
	out.Write(columns)
	for _, item := range items {
		row := make([]string, len(columns))
		for i, key := range columns {
			row[i] = auditCell(item[key])
		}
		out.Write(row)
	}
	out.Flush()
	if out.Error() != nil {
		return fail()
	}
	if _, err = a.roles.Exec(ctx, "INSERT INTO activity_logs(username,action,target,status) VALUES($1,'audit.export',$2,'generated')", user, strconv.Itoa(len(items))); err != nil {
		return fail()
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=kiki-audit.csv")
	w.Write(buf.Bytes())
	return true
}
