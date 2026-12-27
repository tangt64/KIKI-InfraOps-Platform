package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func externalJSON(ctx context.Context, method, address string, payload any, timeout time.Duration) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, errors.New("external API request failed")
	}
	var result any
	err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&result)
	return result, err
}

func (a *accounts) serveExternalAIOps(w http.ResponseWriter, r *http.Request) bool {
	browser := strings.HasPrefix(r.URL.Path, "/console/api/aiops/")
	cli := strings.HasPrefix(r.URL.Path, "/api/v1/aiops/")
	if !browser && !cli {
		return false
	}
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/console/api/aiops/"), "/api/v1/aiops/")
	if !(r.Method == "GET" && (path == "status" || path == "incidents" || cli && strings.HasPrefix(path, "incidents/")) || r.Method == "POST" && (path == "analyze" || cli && path == "incidents")) {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	incident := strings.TrimRight(setting("KIKI_AIOPS_INCIDENT_API", "http://127.0.0.1:18080"), "/")
	analyzer := strings.TrimRight(setting("KIKI_AIOPS_ANALYZER_API", "http://127.0.0.1:18081"), "/")
	dashboard := setting("KIKI_AIOPS_DASHBOARD_URL", "http://127.0.0.1:8081")
	wrap := "result"
	var result any
	var err error
	if path == "status" {
		health := func(base string) map[string]any {
			payload, err := externalJSON(r.Context(), "GET", base+"/health", nil, 5*time.Second)
			if err != nil {
				return map[string]any{"ok": false, "url": base, "error": "Service unavailable"}
			}
			return map[string]any{"ok": true, "url": base, "payload": payload}
		}
		result = map[string]any{"configured": map[string]string{"incident_api": incident, "analyzer_api": analyzer, "dashboard_url": dashboard, "lab_path": setting("KIKI_AIOPS_LAB_PATH", "/work/integrations/ml-ai-ops-lab")}, "incident_api": health(incident), "analyzer_api": health(analyzer), "dashboard": map[string]string{"url": dashboard}}
		wrap = "status"
	} else if r.Method == "GET" && path == "incidents" {
		limit, e := strconv.Atoi(r.URL.Query().Get("limit"))
		if e != nil {
			limit = 20
		}
		items, e := externalJSON(r.Context(), "GET", incident+"/incidents?limit="+strconv.Itoa(max(1, min(limit, 200))), nil, 30*time.Second)
		err = e
		result = map[string]any{"items": items}
		wrap = "incidents"
	} else if r.Method == "GET" {
		id := strings.TrimPrefix(path, "incidents/")
		if id == "" || strings.Contains(id, "/") {
			authError(w, 400, "Invalid incident ID")
			return true
		}
		result, err = externalJSON(r.Context(), "GET", incident+"/incidents/"+url.PathEscape(id), nil, 30*time.Second)
	} else {
		payload := map[string]any{}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		if browser {
			if e := r.ParseMultipartForm(2 << 20); e != nil && !errors.Is(e, http.ErrNotMultipart) {
				authError(w, 400, "Invalid AIOps request")
				return true
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			for _, key := range []string{"incident_id", "error_family", "namespace", "pod", "message"} {
				if value := strings.TrimSpace(r.FormValue(key)); value != "" {
					payload[key] = value
				}
			}
		} else if json.NewDecoder(r.Body).Decode(&payload) != nil {
			authError(w, 422, "Invalid AIOps request")
			return true
		}
		if path == "analyze" {
			if payload["incident_id"] == nil && payload["error_family"] == nil {
				authError(w, 400, "incident_id or error_family is required")
				return true
			}
			result, err = externalJSON(r.Context(), "POST", analyzer+"/analyze", payload, 180*time.Second)
		} else {
			if payload["incident_id"] == nil {
				authError(w, 400, "incident_id is required")
				return true
			}
			result, err = externalJSON(r.Context(), "POST", incident+"/incidents", payload, 30*time.Second)
		}
	}
	if err != nil {
		authError(w, 502, "AIOps service unavailable")
		return true
	}
	if browser {
		writeJSON(w, 200, map[string]any{"ok": true, wrap: result})
	} else {
		writeJSON(w, 200, result)
	}
	return true
}

func (a *accounts) nativeJobCall(r *http.Request, method, path string, body []byte) (any, int) {
	request := r.Clone(r.Context())
	request.Method = method
	request.URL.Path = path
	request.Body = io.NopCloser(bytes.NewReader(body))
	response := &nodePageResponse{header: make(http.Header), status: 200}
	if !a.serveGeneration(response, request) && !a.serveJobs(response, request) && !a.serveJobCollection(response, request) && !a.serveRAG(response, request) && !a.serveRemediation(response, request) {
		return map[string]any{"detail": "Unsupported job action"}, 404
	}
	var result any
	if json.Unmarshal([]byte(response.body.String()), &result) != nil {
		return map[string]any{"detail": "Invalid job API response"}, 502
	}
	return result, response.status
}

func (a *accounts) serveLogOps(w http.ResponseWriter, r *http.Request) bool {
	browser := strings.HasPrefix(r.URL.Path, "/console/api/logops/")
	cli := strings.HasPrefix(r.URL.Path, "/api/v1/logops/")
	if a.roles == nil || !browser && !cli {
		return false
	}
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/console/api/logops/"), "/api/v1/logops/")
	parts := strings.Split(path, "/")
	if path == "status" && r.Method == "GET" {
		if _, ok := a.authorize(w, r, false); !ok {
			return true
		}
		connected := a.roles.Ping(r.Context()) == nil
		detail := any("Database unavailable")
		if connected {
			detail = map[string]string{"status": "ok", "app_name": "KIKI OPS"}
		}
		result := map[string]any{"configured": map[string]string{"base_url": setting("KIKI_LOGOPS_BASE_URL", "http://"+setting("KIKI_GO_ADDR", "127.0.0.1:8090"))}, "api": map[string]any{"ok": connected, "detail": detail}}
		if browser {
			writeJSON(w, 200, map[string]any{"ok": true, "status": result})
		} else {
			writeJSON(w, 200, result)
		}
		return true
	}
	if !(path == "jobs" && (r.Method == "GET" || r.Method == "POST") || browser && path == "job-action" && r.Method == "POST" || cli && parts[0] == "jobs" && (len(parts) == 2 && r.Method == "GET" || len(parts) == 3 && ((parts[2] == "analysis" || parts[2] == "rag-context") && r.Method == "GET" || (parts[2] == "collect" || parts[2] == "vector-index" || parts[2] == "remediate" || parts[2] == "validate" || parts[2] == "dryrun" || parts[2] == "run") && r.Method == "POST"))) {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	target, method := "/api/jobs", r.Method
	var body []byte
	wrap := "result"
	id, action := "", ""
	confirmed := false
	if path == "jobs" {
		if method == "GET" {
			wrap = "jobs"
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
			if browser {
				if err := r.ParseMultipartForm(4 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
					authError(w, 400, "Invalid job request")
					return true
				}
				if r.MultipartForm != nil {
					defer r.MultipartForm.RemoveAll()
				}
				input := generationInput{Title: r.FormValue("title"), Inventory: r.FormValue("inventory"), Group: r.FormValue("group_name"), Prompt: r.FormValue("prompt"), Constraints: strings.FieldsFunc(r.FormValue("constraints"), func(r rune) bool { return r == '\n' }), Mode: "auto"}
				if input.Inventory == "" {
					input.Inventory = "lab"
				}
				if input.Group == "" {
					input.Group = "web"
				}
				body, _ = json.Marshal(input)
			} else {
				body, _ = io.ReadAll(r.Body)
			}
		}
	} else {
		if browser {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
				authError(w, 400, "Invalid job action")
				return true
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			id = strings.TrimSpace(r.FormValue("job_id"))
			action = r.FormValue("action")
			switch strings.ToLower(r.FormValue("confirm")) {
			case "1", "true", "yes", "on":
				confirmed = true
			}
		} else {
			id = parts[1]
			action = "detail"
			if len(parts) == 3 {
				action = parts[2]
			}
			if action == "run" {
				var input struct {
					Confirm bool `json:"confirm"`
				}
				_ = json.NewDecoder(r.Body).Decode(&input)
				confirmed = input.Confirm
			}
		}
		if !inventoryName.MatchString(id) || id == "." || id == ".." {
			authError(w, 400, "Invalid job ID")
			return true
		}
		target += "/" + id
		switch action {
		case "detail":
			method = "GET"
		case "collect":
			target += "/server-logs/collect"
			method = "POST"
		case "analysis":
			target += "/logs/analysis"
			method = "GET"
		case "vector_index", "vector-index":
			target += "/logs/vector-index"
			method = "POST"
		case "rag_context", "rag-context":
			target += "/logs/rag-context"
			method = "GET"
		case "remediate":
			target += "/logs/remediate"
			method = "POST"
		case "validate", "dryrun":
			target += "/" + action
			method = "POST"
		case "run":
			if !confirmed {
				authError(w, 400, "실제 실행은 확인 체크가 필요합니다.")
				return true
			}
			result, status := a.nativeJobCall(r, "GET", target, nil)
			item, _ := result.(map[string]any)
			if status != 200 {
				writeJSON(w, status, result)
				return true
			}
			if item["status"] == "DRYRUN_OK" {
				approved, s := a.nativeJobCall(r, "POST", target+"/approve", nil)
				if s != 200 {
					writeJSON(w, s, approved)
					return true
				}
			}
			target += "/run"
			method = "POST"
		default:
			authError(w, 400, "지원하지 않는 작업입니다.")
			return true
		}
	}
	result, status := a.nativeJobCall(r, method, target, body)
	if status >= 400 {
		writeJSON(w, status, result)
		return true
	}
	if browser {
		writeJSON(w, 200, map[string]any{"ok": true, wrap: result})
	} else {
		writeJSON(w, 200, result)
	}
	return true
}
