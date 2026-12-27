package main

import (
	"testing"
	"time"
)

func TestProbeComparison(t *testing.T) {
	now := time.Now().UTC()
	var events []incidentEvent
	for i, msg := range []string{"TASK [Block 01 · http_health · HTTP 200] ****", "fatal: [a]: FAILED! => {", `"msg": "HTTP health failed port=80 status=503"`, "}", "ok: [b] => {", `"msg": "HTTP health passed port=80 status=200"`, "}", "TASK [other]", "ok: [c] => {", `"msg": "HTTP health passed port=80 status=200"`} {
		events = append(events, incidentEvent{Message: msg, Attributes: map[string]any{"file": "run.log", "line": i + 1, "received_at": now.Format(time.RFC3339Nano)}})
	}
	old := probeReadings(events)
	if len(old) != 2 || old[0].Host != "a" || old[1].Host != "b" || old[1].Line != 6 {
		t.Fatal(old)
	}
	after := []probeReading{{"a", 80, 200, now.Add(time.Minute), 4}, {"b", 81, 200, now.Add(time.Minute), 7}}
	rows := compareProbes(old, after, now)
	if len(rows) != 3 || rows[0].Change != "200 응답 확인" || rows[1].After != nil || rows[2].Before != nil {
		t.Fatal(rows)
	}
	if compareProbes(old, after, now.Add(-time.Second))[0].Change != "진단 전후 순서 확인 불가" {
		t.Fatal("stale source")
	}
	after[0].At = time.Time{}
	if compareProbes(old, after, now)[0].Change != "수신 시각 확인 불가" {
		t.Fatal("missing timestamp")
	}
}
