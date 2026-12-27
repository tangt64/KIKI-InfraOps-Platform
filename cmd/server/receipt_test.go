package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReceiptScope(t *testing.T) {
	dir := t.TempDir()
	write := func(file, text string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data := "start\n\n2026-12-26T12:00:01Z node fatal\nend\n"
	write("run.log", data)
	write("lint.log", "lint\n")
	start := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	sum := sha256.Sum256([]byte(data))
	if err := writeArtifactJSON(dir, "run-received.json", logReceipt{sum[:], []time.Time{start, start, start.Add(2 * time.Second), start.Add(3 * time.Second)}}); err != nil {
		t.Fatal(err)
	}
	events := incidentJobEvents(dir, true)
	if len(events) != 3 || events[1].Host != "node" || events[1].Timestamp != "2026-12-26T12:00:01Z" || events[2].Timestamp != "2026-12-26T12:00:03Z" || events[2].Attributes["clock"] != "controller" {
		t.Fatal(events)
	}
	if len(incidentJobEvents(dir, false)) != 4 {
		t.Fatal("combined scope changed")
	}
	write("run.log", data+"changed\n")
	if incidentQuality(incidentJobEvents(dir, true), nil)["status"] != "insufficient" {
		t.Fatal("stale receipt applied")
	}
}
