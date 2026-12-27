package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/robfig/cron/v3"
)

type calendarEntry struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	Count int       `json:"count"`
}

type calendarSchedule struct {
	id, name, expr, zone string
	due                  time.Time
	seconds              int
}

// A day is defined by the viewer's clock. Cron runs on the schedule's clock,
// whereas a fixed interval always advances by elapsed seconds.
func (s calendarSchedule) project(ctx context.Context, start, end time.Time, days map[string][]calendarEntry, budget *int) error {
	at := s.due
	period := time.Duration(s.seconds) * time.Second
	var spec cron.Schedule
	if s.expr != "" {
		loc, err := time.LoadLocation(s.zone)
		if err != nil {
			return err
		}
		spec, err = scheduleParser.Parse(s.expr)
		if err != nil {
			return err
		}
		at = at.In(loc)
		if at.Before(start) {
			at = spec.Next(start.In(loc).Add(-time.Nanosecond))
		}
	} else if at.Before(start) && period > 0 {
		at = start.Add((period - start.Sub(at)%period) % period)
	}
	for !at.Before(start) && at.Before(end) {
		if *budget <= 0 || ctx.Err() != nil {
			return errors.New("projection limit")
		}
		*budget--
		local := at.In(start.Location())
		key := local.Format("2006-01-02")
		entries := days[key]
		if len(entries) == 0 || entries[len(entries)-1].ID != s.id {
			entries = append(entries, calendarEntry{ID: s.id, Name: s.name, First: local})
		}
		row := &entries[len(entries)-1]
		row.Count++
		row.Last = local
		days[key] = entries
		if spec != nil {
			at = spec.Next(at)
		} else if period > 0 {
			at = at.Add(period)
		} else {
			break
		}
	}
	return nil
}

func (a *accounts) scheduleCalendar(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	zone := q.Get("timezone")
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		authError(w, 422, "표시 시간대를 확인하세요.")
		return true
	}
	start, err := time.ParseInLocation("2006-01", q.Get("month"), loc)
	if err != nil || start.Year() < 1970 || start.Year() > 2200 {
		authError(w, 422, "조회 월을 확인하세요.")
		return true
	}
	end := start.AddDate(0, 1, 0)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := a.roles.Query(ctx, `SELECT s.id,t.name,s.next_run,s.interval_seconds,s.expression,s.timezone FROM job_schedules s JOIN job_templates t ON t.id=s.template_id WHERE s.enabled AND s.next_run<$1 AND (s.next_run>=$2 OR s.expression<>'' OR s.interval_seconds>0) ORDER BY s.id`, end, start)
	fail := func() bool { authError(w, 503, "예약 달력을 조회할 수 없습니다."); return true }
	if err != nil {
		return fail()
	}
	defer rows.Close()
	days := map[string][]calendarEntry{}
	budget := 500000
	for rows.Next() {
		var s calendarSchedule
		if rows.Scan(&s.id, &s.name, &s.due, &s.seconds, &s.expr, &s.zone) != nil {
			return fail()
		}
		if err = s.project(ctx, start, end, days, &budget); err != nil {
			if budget == 0 {
				authError(w, 422, "월별 예상 횟수가 50만 건을 초과합니다.")
				return true
			}
			return fail()
		}
	}
	if rows.Err() != nil {
		return fail()
	}
	writeJSON(w, 200, days)
	return true
}
