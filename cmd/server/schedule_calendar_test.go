package main

import (
	"testing"
	"time"
)

func TestScheduleProjection(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	for _, tc := range []struct {
		month      time.Month
		day, hours int
	}{{3, 8, 23}, {11, 1, 25}} {
		start := time.Date(2026, tc.month, 1, 0, 0, 0, 0, ny)
		end := start.AddDate(0, 1, 0)
		days := map[string][]calendarEntry{}
		budget := 5000
		due := start.Add(-48 * time.Hour)
		for _, s := range []calendarSchedule{{id: "hour", due: due, seconds: 3600}, {id: "cron", due: due, expr: "0 9 * * *", zone: ny.String()}, {id: "once", due: start}, {id: "next", due: end}} {
			if err := s.project(t.Context(), start, end, days, &budget); err != nil {
				t.Fatal(err)
			}
		}
		if len(days) != end.AddDate(0, 0, -1).Day() || len(days[start.Format(time.DateOnly)]) != 3 {
			t.Fatal("month boundaries")
		}
		key := start.AddDate(0, 0, tc.day-1).Format(time.DateOnly)
		if days[key][0].Count != tc.hours {
			t.Fatal(days[key])
		}
		next := start.Add(-time.Second)
		for date := start; date.Before(end); date = date.AddDate(0, 0, 1) {
			var err error
			next, err = nextCalendar("0 9 * * *", ny.String(), next)
			item := days[date.Format(time.DateOnly)][1]
			if err != nil || item.Count != 1 || !item.First.Equal(next) || item.First.Hour() != 9 {
				t.Fatal(item, next, err)
			}
		}
	}
}
