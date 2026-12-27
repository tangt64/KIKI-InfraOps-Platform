package vault

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVaultFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux runner")
	}
	root := t.TempDir()
	key := filepath.Join(root, "key")
	if err := os.WriteFile(key, []byte(rand.Text()), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]string{"qa": key})
	t.Setenv(Key, string(cfg))
	if f, e := Resolve("qa"); f != key || e != nil {
		t.Fatal(e)
	}
	if f, e := Resolve("other"); f != "" || e != nil {
		t.Fatal("cross-inventory access")
	}
	for _, mode := range []os.FileMode{0644, 0700, 0660} {
		if os.Chmod(key, mode) != nil {
			t.Fatal("chmod")
		}
		if _, e := Resolve("qa"); e == nil {
			t.Fatal(mode)
		}
	}
	if os.Remove(key) != nil || os.Symlink("missing", key) != nil {
		t.Fatal("fixture")
	}
	if _, e := Resolve("qa"); e == nil {
		t.Fatal("symlink")
	}
}

func TestAnsibleVault(t *testing.T) {
	if os.Getenv("KIKI_TEST_VAULT") != "1" {
		t.Skip("requires ansible")
	}
	dir := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	key := write("key", rand.Text())
	cfg, _ := json.Marshal(map[string]string{"qa": key})
	t.Setenv(Key, string(cfg))
	file, err := Resolve("qa")
	if err != nil {
		t.Fatal(err)
	}
	value := rand.Text()
	vars := write("vars.yml", "test_value: "+value)
	cmd := exec.Command("ansible-vault", "encrypt", vars)
	cmd.Env = append(os.Environ(), "ANSIBLE_VAULT_PASSWORD_FILE="+file)
	if err := cmd.Run(); err != nil {
		t.Fatal("encrypt", err)
	}
	encrypted, err := os.ReadFile(vars)
	if err != nil || !strings.HasPrefix(string(encrypted), "$ANSIBLE_VAULT;") || strings.Contains(string(encrypted), value) {
		t.Fatal("not encrypted")
	}
	play := write("site.yml", `- hosts: localhost
  connection: local
  gather_facts: false
  vars_files: [vars.yml]
  tasks:
    - ansible.builtin.assert:
        that: test_value | length > 20
    - ansible.builtin.debug:
        var: test_value
      no_log: false`)
	for _, flags := range [][]string{{"--syntax-check"}, {"--check"}, {}} {
		cmd := exec.Command("ansible-playbook", append([]string{"-i", "localhost,", play}, flags...)...)
		cmd.Env = os.Environ()
		out, err := Check(cmd, file)
		if err != nil || strings.Contains(string(out), value) || strings.Contains(strings.Join(cmd.Args, " "), file) {
			t.Fatal("vault check", flags, err)
		}
	}
	write("key", rand.Text())
	cmd = exec.Command("ansible-playbook", "-i", "localhost,", play)
	cmd.Env = os.Environ()
	if _, err = Check(cmd, file); err == nil {
		t.Fatal("wrong key accepted")
	}
}
