package main

import (
	"context"
	"encoding/json"
	"kiki-ops/internal/vault"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var blockedPlaybookPatterns = []struct {
	pattern *regexp.Regexp
	message string
}{
	{regexp.MustCompile(`(?m)^\s*hosts\s*:\s*all\s*$`), "hosts: all 은 허용되지 않습니다."},
	{regexp.MustCompile(`(?m)^\s*(?:-\s*)?(?:ansible\.builtin\.)?shell\s*:`), "shell 모듈 사용이 감지되었습니다."},
	{regexp.MustCompile(`(?m)^\s*(?:-\s*)?(?:ansible\.builtin\.)?command\s*:`), "command 모듈 사용이 감지되었습니다."},
	{regexp.MustCompile(`(?m)^\s*(?:-\s*)?(?:ansible\.builtin\.)?raw\s*:`), "raw 모듈 사용이 감지되었습니다."},
	{regexp.MustCompile(`rm\s+-rf`), "rm -rf 패턴이 감지되었습니다."},
}

func (a *accounts) validateJob(w http.ResponseWriter, r *http.Request, j jobRecord) {
	if j.Status == "RUNNING" || j.Status == "QUEUED" || j.Status == "RESULT_UNKNOWN" || j.Status == "INTERRUPTED" {
		authError(w, 409, "Job is queued or running")
		return
	}
	if !inventoryName.MatchString(j.ID) || j.ID == "." || j.ID == ".." {
		authError(w, 400, "Invalid job ID")
		return
	}
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", j.ID)
	playbook := filepath.Join(dir, "site.yml")
	if _, err := os.Stat(playbook); os.IsNotExist(err) {
		playbook = filepath.Join(dir, "playbook.yml")
	}
	details := map[string]any{"yaml_parse_ok": false, "syntax_check_ok": false, "lint_ok": nil, "policy_ok": false}
	warnings, issues := []string{}, []string{}
	summary := "검증 실패"
	data, err := os.ReadFile(playbook)
	var parsed []any
	if err != nil {
		issues = append(issues, "Entrypoint playbook not found")
		summary = "엔트리 플레이북 없음"
	} else if yaml.Unmarshal(data, &parsed) != nil || parsed == nil {
		issues = append(issues, "YAML 파싱 실패")
		summary = "YAML 파싱 실패"
	} else {
		details["yaml_parse_ok"] = true
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		path, pathErr := ansiblePath(ctx, playbook)
		file, vaultErr := vault.Resolve(j.Inventory)
		if vaultErr != nil || (file != "" && ansibleWSL()) {
			authError(w, 503, "Vault 설정을 확인하세요.")
			return
		}
		if pathErr == nil {
			output, syntaxErr := vault.Check(ansibleCommand(ctx, setting("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook"), "--syntax-check", path), file)
			if os.WriteFile(filepath.Join(dir, "syntax.log"), output, 0600) == nil && syntaxErr == nil {
				details["syntax_check_ok"] = true
			} else {
				issues = append(issues, "ansible-playbook syntax-check 실패")
			}
			output, lintErr := vault.Check(ansibleCommand(ctx, setting("ANSIBLE_LINT_BIN", "ansible-lint"), path), file)
			details["lint_ok"] = lintErr == nil
			if lintErr != nil {
				warnings = append(warnings, "ansible-lint 경고 또는 오류가 있습니다.")
			}
			_ = os.WriteFile(filepath.Join(dir, "lint.log"), output, 0600)
		} else {
			issues = append(issues, "Playbook path unavailable")
		}
		chunks := []string{string(data)}
		roles := filepath.Join(dir, "roles")
		if _, err := os.Stat(roles); err == nil {
			walkErr := filepath.WalkDir(roles, func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() || !strings.HasSuffix(path, ".yml") && !strings.HasSuffix(path, ".yaml") {
					return nil
				}
				contents, e := os.ReadFile(path)
				if e != nil {
					return e
				}
				chunks = append(chunks, string(contents))
				return nil
			})
			if walkErr != nil {
				issues = append(issues, "Unable to inspect role files")
			}
		}
		policyOK := true
		combined := strings.Join(chunks, "\n")
		for _, check := range blockedPlaybookPatterns {
			if check.pattern.MatchString(combined) {
				issues = append(issues, check.message)
				policyOK = false
			}
		}
		if strings.Contains(combined, "become: true") {
			warnings = append(warnings, "become: true 가 포함되어 있습니다. 권한 상승 필요성을 확인하세요.")
		}
		details["policy_ok"] = policyOK
	}
	details["warnings"] = warnings
	details["errors"] = issues
	status := "VALIDATION_FAILED"
	if len(issues) == 0 && details["syntax_check_ok"] == true && details["policy_ok"] == true {
		status = "VALIDATED"
		summary = "검증 성공"
	}
	encoded, _ := json.MarshalIndent(details, "", "  ")
	if os.MkdirAll(dir, 0700) != nil || os.WriteFile(filepath.Join(dir, "validation.json"), encoded, 0600) != nil {
		authError(w, 500, "Validation persistence failed")
		return
	}
	updated, err := scanJob(a.roles.QueryRow(r.Context(), "UPDATE jobs SET status=$2,validation_summary=$3,updated_at=now(),dual_approved_at=NULL WHERE job_id=$1 AND status=$4 AND updated_at=$5 RETURNING "+jobColumns, j.ID, status, summary, j.Status, j.Updated))
	if err != nil {
		authError(w, 409, "Job state changed")
		return
	}
	writeJSON(w, 200, updated)
}
