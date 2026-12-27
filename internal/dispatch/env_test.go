package dispatch

import (
	"strings"
	"testing"
)

func TestToolEnv(t *testing.T) {
	for _, key := range []string{"KIKI_SMTP_PASSWORD", "KIKI_SLACK_WEBHOOK_URL", "KIKI_TEAMS_WEBHOOK_URL", "KIKI_VAULT_FILES", "DATABASE_URL", "PLATFORM_INTERNAL_API_KEY", "LLM_API_KEY"} {
		t.Setenv(key, "controller-test-secret")
	}
	t.Setenv("ANSIBLE_CONFIG", "fixture")
	got := strings.Join(ToolEnv(), "\n")
	if strings.Contains(got, "controller-test-secret") || !strings.Contains(got, "ANSIBLE_CONFIG=fixture") {
		t.Fatal("unexpected environment")
	}
}
