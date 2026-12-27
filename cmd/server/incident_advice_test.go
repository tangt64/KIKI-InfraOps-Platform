package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestProbeSelection(t *testing.T) {
	good := probeChoices("diagnosis", "HTTP 200")
	for key := range probeChoices("diagnosis", "HTTP 503") {
		b, _ := json.Marshal(map[string]string{"choice": key})
		if probeSelection(string(b), probeChoices("diagnosis", "HTTP 503")) != key {
			t.Fatal(key)
		}
		if good[key] == "" && probeSelection(string(b), good) != "" {
			t.Fatal("failure hypothesis leaked into healthy probe")
		}
		if probeSelection(string(b), probeChoices("critic", "HTTP 503")) != "" {
			t.Fatal("critic used hypothesis")
		}
	}
	for _, bad := range []string{"", "{}", `{"choice":"복구 완료"}`, `{"choice":123}`} {
		if probeSelection(bad, good) != "" {
			t.Fatal(bad)
		}
	}
	limited := incidentAdviser(context.Background(), "diagnosis", map[string]any{"http_checks": "HTTP 503"}, "보류", true)
	if limited["mode"] != "evidence-limited" {
		t.Fatal(limited)
	}
}
