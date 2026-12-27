package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectTargetsAndPaths(t *testing.T) {
	inv := filepath.Join(t.TempDir(), "hosts.yml")
	if err := os.WriteFile(inv, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIKI_REMOTE_INVENTORY", "lab")
	t.Setenv("KIKI_REMOTE_GROUP", "qa")
	t.Setenv("KIKI_REMOTE_HOSTS", inv)
	for _, body := range []string{
		`{"inventory":"lab","group":"all","timeout":15,"files":[{"path":"playbook.yml"}]}`,
		`{"inventory":"prod","group":"qa","timeout":15,"files":[{"path":"playbook.yml"}]}`,
		`{"inventory":"lab","group":"qa","timeout":15,"files":[{"path":"site.yml"},{"path":"roles/../../out"}]}`,
	} {
		if err := run(strings.NewReader(body)); err == nil || !strings.Contains(err.Error(), "mismatch") && !strings.Contains(err.Error(), "invalid artifact") {
			t.Fatal(err)
		}
	}
}
