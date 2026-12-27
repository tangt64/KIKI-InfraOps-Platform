package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestForwardSession(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Host != "ops.local" || r.Method != "POST" || r.RequestURI != "/jobs?a=1&a=2" ||
			r.Header.Get("Cookie") != "kiki_user_token=test" || r.Header.Get("X-CSRF-Token") != "token" ||
			string(body) != "payload" || r.Header.Get("X-Forwarded-For") == "spoof" {
			t.Error("request context changed")
		}
		w.Header().Add("Set-Cookie", "kiki_csrf_token=token")
		http.Redirect(w, r, "/dashboard", 303)
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	req := httptest.NewRequest("POST", "http://ops.local/jobs?a=1&a=2", strings.NewReader("payload"))
	req.Header.Set("X-Forwarded-For", "spoof")
	req.Header.Set("Cookie", "kiki_user_token=test")
	req.Header.Set("X-CSRF-Token", "token")
	rec := httptest.NewRecorder()
	handler(target, nil).ServeHTTP(rec, req)
	if rec.Code != 303 || rec.Header().Get("Location") != "/dashboard" || rec.Header().Get("Set-Cookie") != "kiki_csrf_token=token" {
		t.Fatal("session or redirect lost")
	}
}

func TestPostgresReadiness(t *testing.T) {
	dsn := os.Getenv("KIKI_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set KIKI_TEST_POSTGRES_URL for integration test")
	}
	pool, err := database(t.Context(), dsn)
	if err != nil || pool == nil {
		t.Fatal("invalid test database")
	}
	defer pool.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	gateway := handler(target, pool)
	for _, want := range []int{200, 503} {
		rec := httptest.NewRecorder()
		gateway.ServeHTTP(rec, httptest.NewRequest("GET", "/health/ready", nil))
		if rec.Code != want {
			t.Fatalf("got %d, expected %d", rec.Code, want)
		}
		pool.Close()
	}
}
