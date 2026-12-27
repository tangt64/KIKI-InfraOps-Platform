package main

import (
	"encoding/json"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Fixed fact filters only. No log text is interpolated into the playbook.
type recoveryCheck struct{ name, filter string }

var recoveryChecks = map[string]recoveryCheck{
	"disk_full":          {"디스크 마운트와 여유 공간", "ansible_mounts"},
	"oom":                {"메모리 및 스왑 사용량", "ansible_memory_mb"},
	"permission":         {"실행 계정 사용자 ID", "ansible_user_id"},
	"service_failure":    {"시스템 서비스 상태", ""},
	"missing_executable": {"실행 파일 관련 패키지 관리자 확인", "ansible_pkg_mgr"},
	"http_health":        {"HTTP 장애 시 서버 서비스 상태", ""},
	"connection":         {"네트워크 기본 경로", "ansible_default_ipv4"},
	"timeout":            {"지연 원인 점검용 시스템 부하", "ansible_loadavg"},
	"crash_loop":         {"파드 재시작 관련 노드 메모리", "ansible_memory_mb"},
}

func (c recoveryCheck) module() string {
	if c.filter == "" {
		return "ansible.builtin.service_facts"
	}
	return "ansible.builtin.setup"
}

func recoveryCatalog(candidates []map[string]string, signals map[string]int) []map[string]string {
	var mapped map[string]string
	if json.Unmarshal([]byte(setting("KIKI_RECOVERY_SIGNALS", "{}")), &mapped) != nil {
		mapped = nil
	}
	for _, t := range candidates {
		t["kind"] = "registered"
		if signal := mapped[t["id"]]; incidentSignals[signal] != nil {
			t["signal"] = signal
		}
	}
	var keys []string
	for key := range recoveryChecks {
		if signals[key] > 0 {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	checks := []map[string]string{}
	for _, key := range keys {
		c := recoveryChecks[key]
		checks = append(checks, map[string]string{"id": "check:" + key, "name": c.name, "kind": "check", "signal": key, "command": strings.TrimSpace(c.module() + " " + c.filter)})
	}
	return append(checks, candidates...)
}

func diagnosticTemplate(id, inventory, group string, signals map[string]int) (jobTemplate, bool) {
	key, found := strings.CutPrefix(id, "check:")
	c, ok := recoveryChecks[key]
	if !found || !ok || signals[key] < 1 || !inventoryName.MatchString(group) || group == "all" || group == "." || group == ".." {
		return jobTemplate{}, false
	}
	options := map[string]any{}
	variable := "check_result.ansible_facts.services | dict2items | selectattr('value.state', 'equalto', 'failed') | map(attribute='key') | list"
	if c.filter != "" {
		options["filter"] = []string{c.filter}
		variable = "check_result.ansible_facts." + c.filter
	}
	tasks := []map[string]any{
		{"name": c.name, c.module(): options, "register": "check_result"},
		{"name": "점검 결과", "ansible.builtin.debug": map[string]string{"var": variable}},
	}
	data, err := yaml.Marshal([]map[string]any{{"name": c.name, "hosts": group, "gather_facts": false, "tasks": tasks}})
	if err != nil {
		return jobTemplate{}, false
	}
	return jobTemplate{ID: id, Name: c.name, Source: jobRecord{Inventory: inventory, Group: group, Prompt: c.name, YAML: string(data)}, Files: []generatedFile{{Path: "playbook.yml", Content: string(data)}}}, true
}
