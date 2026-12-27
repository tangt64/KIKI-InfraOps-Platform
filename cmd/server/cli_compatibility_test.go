package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestNativeCLICompatibility(t *testing.T) {
	t.Setenv("PLATFORM_REQUIRE_AUTH", "false")
	work := t.TempDir()
	t.Setenv("WORK_DIR", work)
	t.Setenv("DATA_DIR", work)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected upstream path: %s", r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "---\nexample: value\n"}}}})
	}))
	defer mock.Close()
	t.Setenv("LLM_BASE_URL", mock.URL+"/v1")
	route := (&accounts{}).nativeHandler(http.NotFoundHandler())
	post := func(path, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		route.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s: expected %d, got %d: %s", path, status, rec.Code, rec.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	response := post("/api/v1/generate", `{"prompt":"Create a Heat template","target":"heat","verify":"all"}`, 200)
	if response["target"] != "heat" || response["yaml"] != "---\nexample: value\n" {
		t.Fatal(response)
	}
	response = post("/v1/chat/completions", `{"model":"test","messages":[{"role":"user","content":"hello"}]}`, 200)
	if response["choices"] == nil {
		t.Fatal(response)
	}
	post("/api/v1/generate/role", `{"prompt":"nginx role","save":true}`, 400)
	response = post("/api/v1/generate/role", `{"prompt":"Rocky nginx role, port 8080","save":true,"confirm":true}`, 200)
	if response["role_name"] != "nginx" || len(response["files"].([]any)) != 9 || len(response["saved_paths"].([]any)) != 9 {
		t.Fatal(response)
	}
	for _, file := range response["files"].([]any) {
		item := file.(map[string]any)
		path := item["path"].(string)
		contents := item["content"].(string)
		if strings.HasSuffix(path, ".yml") {
			var parsed any
			if err := yaml.Unmarshal([]byte(contents), &parsed); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
		}
		data, err := os.ReadFile(filepath.Join(work, path))
		if err != nil || string(data) != contents {
			t.Fatalf("%s: %v", path, err)
		}
	}
	post("/api/v1/generate/role", `{"prompt":"nginx role","save":true,"confirm":true}`, 400)
	post("/api/v1/run/ansible", `{"yaml":"- hosts: localhost","mode":"apply","confirm":true}`, 401)
	post("/api/v1/run/ansible", `{"yaml":"[","mode":"syntax"}`, 400)
	post("/api/v1/run/ansible", `{"yaml":"- hosts: localhost","mode":"syntax"}`, 503)
}
