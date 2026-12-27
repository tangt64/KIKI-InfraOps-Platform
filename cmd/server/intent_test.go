package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeIntent(t *testing.T) {
	t.Setenv("PLATFORM_REQUIRE_AUTH", "false")
	route := (&accounts{}).nativeHandler(http.NotFoundHandler())
	req := httptest.NewRequest("POST", "/api/v1/intent", strings.NewReader(`{"prompt":"Rocky nginx 역할 생성, 8080 포트 문법 검사"}`))
	rec := httptest.NewRecorder()
	route.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"target":"role"`) || !strings.Contains(rec.Body.String(), `"service_port":8080`) || !strings.Contains(rec.Body.String(), `"os_family":"rhel"`) {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}
