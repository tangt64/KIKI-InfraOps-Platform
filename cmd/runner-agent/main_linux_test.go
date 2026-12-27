package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestHeartbeatRecovery(t *testing.T) {
	t.Setenv("KIKI_RUNNER_NAME", "QA")
	t.Setenv("KIKI_RUNNER_POOL", "lab")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Name, Pool string
			CPU        int
		}
		if r.TLS == nil || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Name != "QA" || payload.Pool != "lab" || payload.CPU < 1 {
			t.Error("invalid report")
		}
		switch calls.Add(1) {
		case 1, 2:
			w.WriteHeader(503)
		case 4:
			cancel()
		}
	}))
	defer server.Close()
	report(ctx, server.Client(), server.URL, "test", time.Millisecond)
	if calls.Load() != 4 || ctx.Err() != context.Canceled {
		t.Fatal(calls.Load(), ctx.Err())
	}
}
