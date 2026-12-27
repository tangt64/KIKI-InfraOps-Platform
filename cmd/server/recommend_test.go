package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoveryChecks(t *testing.T) {
	t.Setenv("KIKI_RECOVERY_SIGNALS", `{"restore":"disk_full"}`)
	for key := range incidentSignals {
		signals := map[string]int{key: 1}
		options := recoveryCatalog([]map[string]string{{"id": "restore", "name": "restore quota"}}, signals)
		if len(options) != 2 || options[1]["signal"] != "disk_full" || options[0]["signal"] != key {
			t.Fatal(options)
		}
		check, ok := diagnosticTemplate(options[0]["id"], "lab", "qa", signals)
		if !ok || !strings.Contains(check.Source.YAML, "hosts: qa") {
			t.Fatal(key)
		}
		if os.Getenv("KIKI_TEST_RECOVERY_CHECKS") == "1" {
			play := filepath.Join(t.TempDir(), "play.yml")
			if err := os.WriteFile(play, []byte(check.Source.YAML), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("ansible-playbook", "-i", "qa,", "-c", "local", play)
			cmd.Env = append(os.Environ(), "ANSIBLE_NOCOLOR=1", "ANSIBLE_STDOUT_CALLBACK=default")
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "changed=0") || strings.Contains(string(out), "VARIABLE IS NOT DEFINED") {
				t.Fatal(key, err)
			}
			t.Log(key, "changed=0")
		}
		for _, rule := range blockedPlaybookPatterns {
			if rule.pattern.MatchString(check.Source.YAML) {
				t.Fatal(key, rule.message)
			}
		}
		if _, ok = diagnosticTemplate(options[0]["id"], "lab", "qa", nil); ok {
			t.Fatal("missing signal")
		}
		if _, ok = diagnosticTemplate(options[0]["id"], "lab", "all", signals); ok {
			t.Fatal("unbounded group")
		}
	}
}

func TestRecoveryRecommendation(t *testing.T) {
	if matchRecovery([]string{"네트워크 점검"}, "네트워크 점검", "disk_full") != -1 || matchRecovery([]string{"디스크", "디스크"}, "디스크", "disk_full") != -1 || matchRecovery([]string{"네트워크"}, "디스크", "disk_full") != -1 {
		t.Fatal("unsafe match")
	}
	options := []map[string]string{{"id": "network", "name": "네트워크 연결 상태 확인"}, {"id": "disk", "name": "파일시스템 디스크 여유 공간 조회"}}
	signals := map[string]int{"disk_full": 4, "timeout": 0}
	for _, tc := range []struct {
		signals map[string]int
		limited bool
	}{{signals, true}, {map[string]int{"timeout": 0}, false}} {
		if recommendRecovery(context.Background(), options, tc.signals, tc.limited)["status"] != "held" {
			t.Fatal("insufficient evidence")
		}
	}
	if os.Getenv("KIKI_TEST_LIVE_RECOMMEND") == "1" {
		options = append(options, map[string]string{"name": "디스크 사용량 경고 설정 변경", "id": "edit"})
		result := recommendRecovery(context.Background(), options, signals, false)
		t.Log(result)
		if result["template_id"] != "disk" || result["signal"] != "disk_full" {
			t.Fatal("unexpected suggestion")
		}
	}
}
