package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Detect intent deterministically, using the same precedence as the original CLI.
func detectIntent(prompt, inventory string) map[string]any {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(lower, word) {
				return true
			}
		}
		return false
	}
	capture := func(patterns ...string) string {
		for _, pattern := range patterns {
			if match := regexp.MustCompile(`(?i)` + pattern).FindStringSubmatch(prompt); len(match) > 1 {
				return match[1]
			}
		}
		return ""
	}
	target, mode, verify, family, risk := "ansible", "syntax", "syntax", "auto", "low"
	switch {
	case has("role", "roles/", "scaffold", "롤", "역할"):
		target = "role"
	case has("heat", "hot template", "stack template", "히트"):
		target = "heat"
	case has("openstack", "osp", "tenant", "flavor", "floating ip", "오픈스택"):
		target = "osp"
	case has("kubernetes", "k8s", "deployment", "namespace", "ingress", "kubectl", "쿠버네티스"):
		target = "k8s"
	}
	switch {
	case has("syntax", "문법"):
		mode = "syntax"
	case has("dry-run", "dry run", "check", "체크", "점검"):
		mode = "check"
	case has("apply", "run", "execute", "실행", "적용"):
		mode = "apply"
	}
	if has("best practice", "idempotent", "멱등", "권장") {
		verify = "all"
	}
	switch {
	case has("rocky", "rhel", "redhat", "centos", "alma"):
		family = "rhel"
	case has("ubuntu", "debian"):
		family = "debian"
	}
	switch {
	case has("delete", "remove", "destroy", "absent", "reboot", "poweroff", "삭제", "제거", "재부팅", "종료"):
		risk = "high"
	case mode == "apply" || has("restart", "reload", "firewall", "selinux", "재시작", "방화벽"):
		risk = "medium"
	}
	if inventory == "" {
		inventory = capture(`(?:inventory|인벤토리|대상|hosts?)\s*[:=]\s*([A-Za-z0-9_.,:/\\\-\[\]]+)`, `--inventory\s+([A-Za-z0-9_.,:/\\\-\[\]]+)`)
	}
	role := ""
	for _, pattern := range []string{`(?:role|롤|역할)\s*(?:name|이름)?\s*[:=]\s*([A-Za-z][A-Za-z0-9_-]*)`, `(?:role|롤|역할)\s+([A-Za-z][A-Za-z0-9_-]*)`, `([A-Za-z][A-Za-z0-9_-]*)\s*(?:role|롤|역할)`} {
		candidate := strings.ReplaceAll(strings.ToLower(capture(pattern)), "-", "_")
		if candidate != "" && candidate != "for" && candidate != "with" && candidate != "to" {
			role = candidate
			break
		}
	}
	port, _ := strconv.Atoi(capture(`(?:port|포트)\s*(?:=|:|는|은)?\s*(\d{2,5})`, `(\d{2,5})\s*(?:port|포트)`))
	if port < 1 || port > 65535 {
		port = 0
	}
	variables := map[string]any{}
	serviceName := ""
	services := []struct {
		name, pkg, service string
		port               int
	}{{"nginx", "nginx", "nginx", 80}, {"httpd", "httpd", "httpd", 80}, {"apache", "httpd", "httpd", 80}, {"mariadb", "mariadb-server", "mariadb", 3306}, {"mysql", "mysql-server", "mysqld", 3306}, {"postgresql", "postgresql-server", "postgresql", 5432}, {"redis", "redis", "redis", 6379}, {"haproxy", "haproxy", "haproxy", 80}}
	for _, service := range services {
		if has(service.name) {
			serviceName = service.name
			if role == "" {
				role = service.name
			}
			if port == 0 {
				port = service.port
			}
			variables["package_name"] = service.pkg
			variables["service_name"] = service.service
			break
		}
	}
	if port != 0 {
		variables["service_port"] = port
	}
	reasons := []string{"target=" + target, "mode=" + mode, "verify=" + verify}
	if role != "" {
		reasons = append(reasons, "role_name="+role)
	}
	if serviceName != "" {
		reasons = append(reasons, "service="+serviceName)
	}
	var invValue, roleValue any
	if inventory != "" {
		invValue = inventory
	}
	if role != "" {
		roleValue = role
	}
	return map[string]any{"target": target, "mode": mode, "verify": verify, "inventory": invValue, "role_name": roleValue, "os_family": family, "variables": variables, "risk_level": risk, "needs_confirmation": risk != "low", "reasons": reasons}
}

func (a *accounts) serveIntent(w http.ResponseWriter, r *http.Request) bool {
	browser := r.URL.Path == "/console/api/intent"
	if r.Method != "POST" || (!browser && r.URL.Path != "/api/v1/intent") {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input struct {
		Prompt    string `json:"prompt"`
		Inventory string `json:"inventory"`
	}
	if browser {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			authError(w, 400, "Invalid form")
			return true
		}
		input.Prompt = r.FormValue("prompt")
		input.Inventory = r.FormValue("inventory")
	} else if json.NewDecoder(r.Body).Decode(&input) != nil {
		authError(w, 422, "Invalid intent request")
		return true
	}
	if strings.TrimSpace(input.Prompt) == "" {
		authError(w, 422, "Prompt is required")
		return true
	}
	result := detectIntent(input.Prompt, input.Inventory)
	if browser {
		writeJSON(w, 200, map[string]any{"ok": true, "intent": result})
	} else {
		writeJSON(w, 200, result)
	}
	return true
}
