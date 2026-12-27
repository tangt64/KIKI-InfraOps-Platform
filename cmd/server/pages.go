package main

import (
	"bytes"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type pageData struct {
	Active            string
	Title             string
	Class             string
	Inventories       []string
	DefaultInventory  string
	Jobs              []jobRecord
	Job               jobRecord
	Dashboard         dashboardData
	CanManage         bool
	CanRun            bool
	Nodes             []map[string]any
	Node              map[string]any
	Snapshots         []map[string]any
	Analyses          []map[string]any
	Collections       []map[string]any
	Summary           map[string]int
	Worker            map[string]any
	GrafanaURL        string
	LLM               llmConfig
	Prompts           promptSettings
	FirstInventory    string
	AgentRoles        []agentDefinition
	AgentTools        []agentDefinition
	PromptText        string
	PromptSystem      string
	PromptTemperature string
	PromptResponse    string
	SettingsMessage   string
	CSRFToken         string
}

func nativePageTemplate(name string) (*template.Template, error) {
	guide, err := os.ReadFile("web/templates/guide.html")
	if err != nil {
		return nil, err
	}
	if name == "console" {
		source, err := os.ReadFile("apps/kiki-infra-agent/Containers/kiki-web/templates/index.html")
		if err != nil {
			return nil, err
		}
		base, err := os.ReadFile("web/templates/base.html")
		if err != nil {
			return nil, err
		}
		layout := string(base)
		start, end := strings.Index(layout, "<header"), strings.Index(layout, "</header>")
		if start < 0 || end < start {
			return nil, os.ErrInvalid
		}
		header := layout[start : end+len("</header>")]
		header = strings.ReplaceAll(header, "data-auth-status", "id=\"auth-status\"")
		header = strings.ReplaceAll(header, "data-auth-logout", "id=\"auth-logout\"")
		header = strings.ReplaceAll(header, `<a href="/" data-auth-login-link>로그인</a>`, "")
		html := strings.NewReplacer(`{% include "shared_header.html" %}`, header, `{% include "menu_guide.html" %}`, `{{template "guide" .}}`, `{% include "agent_strip.html" %}`, `{{template "agentStrip" .}}`).Replace(string(source))
		return template.New("console").Funcs(template.FuncMap{"icon": pageIcon}).Parse(html + string(guide))
	}
	if name == "dashboard" || name == "runners" {
		base, err := os.ReadFile("web/templates/base.html")
		if err != nil {
			return nil, err
		}
		body, err := os.ReadFile("web/templates/" + name + ".html")
		if err != nil {
			return nil, err
		}
		return template.New("page").Funcs(template.FuncMap{"jobLabel": jobStatusLabel, "icon": pageIcon}).Parse(strings.Replace(string(base), "{{template \"body\" .}}", string(body), 1) + string(guide))
	}
	// Reuse the existing page bodies and preserve their form IDs and client scripting.
	data, err := os.ReadFile(filepath.Join("app", "templates", name+".html"))
	if err != nil {
		return nil, err
	}
	source := string(data)
	start := strings.Index(source, "{% block content %}")
	if start < 0 {
		return nil, os.ErrInvalid
	}
	end := strings.Index(source[start+len("{% block content %}"):], "{% endblock %}")
	if start < 0 || end < 0 {
		return nil, os.ErrInvalid
	}
	body := source[start+len("{% block content %}") : start+len("{% block content %}")+end]
	// These three pages contain only simple value/loop expressions.
	switch name {
	case "login":
		start := strings.Index(body, "{% if request is defined")
		if start >= 0 {
			end := strings.Index(body[start:], "{% endif %}")
			if end >= 0 {
				body = body[:start] + body[start+end+len("{% endif %}"):]
			}
		}
	case "index":
		body = strings.NewReplacer("{% for inv in inventories %}", "{{range .Inventories}}", "{% if inv == default_inventory %}", "{{if eq . $.DefaultInventory}}", "{% endif %}", "{{end}}", "{{ inv }}", "{{.}}", "{% endfor %}", "{{end}}").Replace(body)
	case "jobs":
		body = strings.NewReplacer("{% for job in jobs %}", "{{range .Jobs}}", "{% else %}", "{{else}}", "{% endfor %}", "{{end}}", "{{ job.job_id }}", "{{.ID}}", "{{ job.title }}", "{{.Title}}", "{{ job.inventory }}", "{{.Inventory}}", "{{ job.group_name }}", "{{.Group}}", "{{ job.status }}", "{{.Status}}", "{{ job.created_at }}", "{{.Created}}").Replace(body)
	case "job_detail":
		body = strings.NewReplacer("{% if job %}", "{{if .Job.ID}}", "{% else %}", "{{else}}", "{% endif %}", "{{end}}", "{{ job.job_id }}", "{{.Job.ID}}", "{{ job.title }}", "{{.Job.Title}}", "{{ job.inventory }}", "{{.Job.Inventory}}", "{{ job.group_name }}", "{{.Job.Group}}", "{{ job.status }}", "{{.Job.Status}}", "{{ job.summary }}", "{{.Job.Summary}}", "{{ job.prompt }}", "{{.Job.Prompt}}", "{{ job.generated_yaml }}", "{{.Job.YAML}}", "{{ job.validation_summary }}", "{{.Job.Validation}}", "{{ job.dryrun_summary }}", "{{.Job.Dryrun}}", "{{ job.run_summary }}", "{{.Job.Run}}").Replace(body)
	case "monitoring":
		body = strings.NewReplacer(`{% from "agent_icons.html" import icon %}`, "", `{{ 'true' if can_manage else 'false' }}`, "{{.CanManage}}", `{{ 'true' if can_run else 'false' }}`, "{{.CanRun}}", `{{ icon('search') }}`, "", "python -m app.monitor_worker", "go run ./cmd/server monitor").Replace(body)
	case "prompt":
		body = strings.NewReplacer("{{ prompt }}", "{{.PromptText}}", "{{ system_prompt }}", "{{.PromptSystem}}", "{{ temperature }}", `{{if .PromptTemperature}}{{.PromptTemperature}}{{else}}0.2{{end}}`, "질문을 보내면 답변이 여기에 표시됩니다.", `{{if .PromptResponse}}{{.PromptResponse}}{{else}}질문을 보내면 답변이 여기에 표시됩니다.{{end}}`).Replace(body)
	case "rag":
		body = strings.NewReplacer("{% for job in jobs %}", "{{range .Jobs}}", "{% endfor %}", "{{end}}", "{{ job.job_id }}", "{{.ID}}", "{{ job.title }}", "{{.Title}}", "{{ job.status }}", "{{.Status}}", "{{ icon('logs') }}", `{{icon "logs"}}`, "{{ icon('search') }}", `{{icon "search"}}`, "{{ icon('shield') }}", `{{icon "shield"}}`, "{{ icon('code') }}", `{{icon "code"}}`, "{{ icon('terminal') }}", `{{icon "terminal"}}`).Replace(body)
	case "job_logs":
		body = strings.NewReplacer("{% if job %}", "{{if .Job.ID}}", "{% else %}", "{{else}}", "{% endif %}", "{{end}}", "{{ job.job_id }}", "{{.Job.ID}}", "{{ job.title }}", "{{.Job.Title}}", "{{ job.inventory }}", "{{.Job.Inventory}}", "{{ job.group_name }}", "{{.Job.Group}}").Replace(body)
	case "nodes", "node_detail":
		body = convertNodePage(body, name)
	case "settings":
		body = strings.NewReplacer("{{ llm.base_url }}", "{{.LLM.BaseURL}}", "{{ llm.model }}", "{{.LLM.Model}}", "{% if llm.api_key %}", "{{if .LLM.APIKey}}", "{% else %}", "{{else}}", "{% endif %}", "{{end}}", "{{ message or 'Current LLM settings loaded.' }}", `{{if .SettingsMessage}}{{.SettingsMessage}}{{else}}Current LLM settings loaded.{{end}}`, "{{ message or 'Current system prompts loaded.' }}", `{{if .SettingsMessage}}{{.SettingsMessage}}{{else}}Current system prompts loaded.{{end}}`, "{{ prompts.generation_system_prompt }}", "{{.Prompts.Generation}}", "{{ prompts.remediation_system_prompt }}", "{{.Prompts.Remediation}}", "{{ inventories[0] if inventories else 'prod' }}", "{{.FirstInventory}}").Replace(body)
	case "agents":
		body = strings.NewReplacer("{% for key, role in roles.items() %}", "{{range .AgentRoles}}", "{% for key, tool in tools.items() %}", "{{range .AgentTools}}", "{% endfor %}", "{{end}}", "{{ key }}", "{{.Key}}", "{{ role[0] }}", "{{.Label}}", "{{ role[2] }}", "{{.Description}}", "{{ icon(role[1]) }}", "{{icon .Icon}}", "{{ tool[0] }}", "{{.Label}}", "{{ tool[2] }}", "{{.Description}}", "{{ icon(tool[1]) }}", "{{icon .Icon}}", "{% if key in available %}", "{{if .Available}}", "{% if key not in available %}", "{{if not .Available}}", "{% if not can_run %}", "{{if not .CanRun}}", "{% else %}", "{{else}}", "{% endif %}", "{{end}}", "{{ icon('shield') }}", `{{icon "shield"}}`, "{{ icon('terminal') }}", `{{icon "terminal"}}`).Replace(body)
	}
	if name == "prompt" || name == "settings" {
		body = strings.NewReplacer(`action="/prompt" class="stack-form">`, `action="/prompt" class="stack-form"><input type="hidden" name="csrf_token" value="{{.CSRFToken}}">`, `action="/settings/llm" class="stack-form">`, `action="/settings/llm" class="stack-form"><input type="hidden" name="csrf_token" value="{{.CSRFToken}}">`, `action="/settings/prompts" class="stack-form">`, `action="/settings/prompts" class="stack-form"><input type="hidden" name="csrf_token" value="{{.CSRFToken}}">`).Replace(body)
	}
	base, err := os.ReadFile("web/templates/base.html")
	if err != nil {
		return nil, err
	}
	return template.New("page").Funcs(template.FuncMap{"icon": pageIcon, "display": displayValue, "percent": percentValue, "jsonText": jsonText, "joinValues": joinValues}).Parse(strings.Replace(string(base), "{{template \"body\" .}}", body, 1) + string(guide))
}

func (a *accounts) servePages(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "GET" || a.roles == nil {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/static/") {
		http.StripPrefix("/static/", http.FileServer(http.Dir("app/static"))).ServeHTTP(w, r)
		return true
	}
	if strings.HasPrefix(r.URL.Path, "/console/static/") {
		http.StripPrefix("/console/static/", http.FileServer(http.Dir("apps/kiki-infra-agent/Containers/kiki-web/static"))).ServeHTTP(w, r)
		return true
	}
	page, name, title, class := "", "", "", ""
	switch r.URL.Path {
	case "/":
		page, name, title, class = "login", "login", "로그인", "login-layout"
	case "/main":
		page, name, title, class = "main", "index", "자동화", "two-column"
	case "/jobs":
		page, name, title = "jobs", "jobs", "작업 이력"
	case "/runners":
		page, name, title = "runners", "runners", "러너 관리"
	case "/dashboard":
		page, name, title, class = "dashboard", "dashboard", "대시보드", "overview"
	case "/monitoring":
		page, name, title = "monitoring", "monitoring", "모니터링"
	case "/terminal":
		page, name, title, class = "terminal", "terminal", "웹 터미널", "advanced-page"
	case "/prompt":
		page, name, title = "prompt", "prompt", "LLM 대화"
	case "/rag":
		page, name, title = "rag", "rag", "로그 분석"
	case "/nodes":
		page, name, title, class = "nodes", "nodes", "VM 상태", "advanced-page"
	case "/settings":
		page, name, title, class = "settings", "settings", "설정", "advanced-page"
	case "/agents":
		page, name, title = "agents", "agents", "에이전트"
	case "/console/", "/console":
		page, name, title = "console", "console", "연결 · 진단"
	default:
		if strings.HasPrefix(r.URL.Path, "/jobs/") && strings.Count(r.URL.Path, "/") == 2 {
			page, name, title = "jobs", "job_detail", "Job Detail"
		} else if strings.HasPrefix(r.URL.Path, "/jobs/") && strings.Count(r.URL.Path, "/") == 3 && strings.HasSuffix(r.URL.Path, "/logs") {
			page, name, title = "jobs", "job_logs", "로그 분석"
		} else if strings.HasPrefix(r.URL.Path, "/nodes/") && strings.Count(r.URL.Path, "/") == 2 {
			page, name, title = "nodes", "node_detail", "VM 상태"
		} else {
			return false
		}
	}
	token := cookieValue(r, "kiki_user_token")
	authenticated := !enabled("PLATFORM_REQUIRE_AUTH", "true")
	role := "admin"
	if !authenticated && token != "" {
		user, err := a.identity(r.Context(), token)
		authenticated = err == nil
		if authenticated {
			role = a.role(r.Context(), user)
		}
	}
	if page == "login" && authenticated {
		http.Redirect(w, r, "/dashboard", 303)
		return true
	}
	if page != "login" && !authenticated {
		http.Redirect(w, r, "/?next="+r.URL.EscapedPath(), 303)
		return true
	}
	csrf := cookieValue(r, "kiki_csrf_token")
	if csrf == "" {
		value, err := randomHex(32)
		if err != nil {
			authError(w, 500, "Session unavailable")
			return true
		}
		csrf = value
		http.SetCookie(w, &http.Cookie{Name: "kiki_csrf_token", Value: value, Path: "/", Secure: enabled("CSRF_COOKIE_SECURE", "false"), SameSite: http.SameSiteStrictMode})
	}
	data := pageData{Active: page, Title: title, Class: class, Inventories: inventoryNames(), DefaultInventory: setting("DEFAULT_INVENTORY", "lab")}
	data.CSRFToken = csrf
	data.CanManage = role == "admin"
	data.CanRun = role == "admin" || role == "operator"
	if name == "agents" {
		data.AgentRoles = agentRoles
		data.AgentTools = agentTools("")
	}
	if name == "settings" {
		data.LLM = loadLLM()
		data.Prompts = getPrompts()
		data.FirstInventory = "prod"
		if len(data.Inventories) > 0 {
			data.FirstInventory = data.Inventories[0]
		}
	}
	if name == "nodes" || name == "node_detail" {
		if err := a.fillNodePage(r, &data, name); err != nil {
			authError(w, 503, "Node page unavailable")
			return true
		}
	}
	if name == "dashboard" {
		var err error
		data.Dashboard, err = a.dashboardData(r.Context(), r.URL.Query().Get("days"))
		if err != nil {
			authError(w, 503, "Dashboard storage unavailable")
			return true
		}
	}
	if name == "jobs" || name == "rag" {
		rows, err := a.roles.Query(r.Context(), "SELECT "+jobColumns+" FROM jobs ORDER BY created_at DESC")
		if err != nil {
			authError(w, 503, "Job storage unavailable")
			return true
		}
		defer rows.Close()
		for rows.Next() {
			job, e := scanJob(rows)
			if e != nil {
				authError(w, 503, "Job storage unavailable")
				return true
			}
			data.Jobs = append(data.Jobs, job)
		}
		if rows.Err() != nil {
			authError(w, 503, "Job storage unavailable")
			return true
		}
	}
	if name == "job_detail" || name == "job_logs" {
		found, err := scanJob(a.roles.QueryRow(r.Context(), "SELECT "+jobColumns+" FROM jobs WHERE job_id=$1", strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/jobs/"), "/logs")))
		if err == nil {
			data.Job = found
		}
	}
	return renderNativePage(w, r, name, data)
}

func renderNativePage(w http.ResponseWriter, r *http.Request, name string, data pageData) bool {
	t, err := nativePageTemplate(name)
	if err != nil {
		authError(w, 500, "Page template unavailable")
		return true
	}
	var body bytes.Buffer
	if t.Execute(&body, data) != nil {
		authError(w, 500, "Page rendering failed")
		return true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, name+".html", time.Time{}, bytes.NewReader(body.Bytes()))
	return true
}
