package main

import (
	"testing"
	"time"
)

func TestCalendarZone(t *testing.T) {
	start := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	next, err := nextCalendar("0 9 * * 1-5", "Asia/Seoul", start)
	if err != nil || !next.Equal(start.AddDate(0, 0, 3)) {
		t.Fatal(next, err)
	}
	for _, expr := range []string{"60 4 * * *", "@daily", "0 0 31 2 *", "TZ=UTC 0 9 * * *"} {
		if _, err := nextCalendar(expr, "UTC", start); err == nil {
			t.Error(expr)
		}
	}
}
