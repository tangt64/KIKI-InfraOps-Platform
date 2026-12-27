package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReadProjectRevision(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	file := filepath.Join(repo, "test.yml")
	if err := os.WriteFile(file, []byte("title: ping\nblocks:\n  - module: ping\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "test.yml")
	git("-c", "user.name=QA", "-c", "user.email=qa@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	if err := os.WriteFile(file, []byte("uncommitted"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, sha, err := readProject(t.Context(), repo, "HEAD", "test.yml")
	if err != nil || len(sha) < 12 || cfg.Blocks[0].Module != "ping" {
		t.Fatal(err, cfg)
	}
	if _, _, err = readProject(t.Context(), repo, "HEAD", "../test.yml"); err == nil {
		t.Fatal("traversal")
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	git("clone", "--bare", "-q", repo, origin)
	git("remote", "add", "origin", origin)
	git("push", "-q", "origin", "HEAD:refs/heads/qa")
	got, commit, err := readRemoteProject(t.Context(), repo, "origin", "refs/heads/qa", "test.yml")
	if err != nil || commit != sha || got.Title != "ping" {
		t.Fatal(err, commit)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/jobs/builder" {
			t.Error(r.URL.Path)
		}
		io.WriteString(w, `{"job_id":"draft"}`)
	}))
	defer server.Close()
	create := func(pin string) error {
		command := projectCommand(&client{endpoint: server.URL, http: server.Client(), format: "json"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)
		command.SetArgs([]string{"test.yml", "--repo", repo, "--remote", "origin", "--ref", "refs/heads/qa", "--pin", pin, "--inventory", "lab", "--group", "qa", "--create"})
		return command.ExecuteContext(t.Context())
	}
	if create("") == nil || calls.Load() != 0 {
		t.Fatal("unreviewed remote draft")
	}
	if err = create(sha); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	git("-c", "user.name=QA", "-c", "user.email=qa@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "advance", "--allow-empty")
	git("push", "-q", "origin", "HEAD:refs/heads/qa")
	if err = create(sha); err == nil || !strings.Contains(err.Error(), "commit changed") || calls.Load() != 1 {
		t.Fatal("stale draft", err)
	}
	if data, e := os.ReadFile(file); e != nil || string(data) != "uncommitted" {
		t.Fatal("working file changed")
	}
}
