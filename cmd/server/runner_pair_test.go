package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Test-only endpoint inside a disposable container sharing the controller's
// loopback network. Only the fixture's public key and fixed command are accepted.
func TestIsolatedPeer(t *testing.T) {
	if os.Getenv("KIKI_PAIR_FIXTURE") != "1" {
		t.Skip("disposable runner container only")
	}
	read := func(name string) []byte {
		b, err := os.ReadFile("/tmp/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	host, err := ssh.ParsePrivateKey(read("host"))
	if err != nil {
		t.Fatal(err)
	}
	client, _, _, _, err := ssh.ParseAuthorizedKey(read("client.pub"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if meta.User() != "pair" || string(key.Marshal()) != string(client.Marshal()) {
			return nil, fmt.Errorf("untrusted fixture")
		}
		return nil, nil
	}}
	cfg.AddHostKey(host)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err = os.WriteFile("/tmp/endpoint", []byte(listener.Addr().String()), 0600); err != nil {
		t.Fatal(err)
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		go pairSession(conn, cfg)
	}
}

func pairSession(conn net.Conn, cfg *ssh.ServerConfig) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(40 * time.Second))
	server, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer server.Close()
	go ssh.DiscardRequests(reqs)
	session := <-chans
	if session == nil || session.ChannelType() != "session" {
		return
	}
	ch, events, err := session.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	for event := range events {
		var payload struct{ Command string }
		if event.Type != "exec" || ssh.Unmarshal(event.Payload, &payload) != nil || payload.Command != "kiki-remote-run" {
			event.Reply(false, nil)
			continue
		}
		event.Reply(true, nil)
		// One-shot TCP reset after SSH authentication and exec, before dispatch.
		if os.Remove("/tmp/reset-next") == nil {
			if tcp, ok := conn.(*net.TCPConn); ok {
				tcp.SetLinger(0)
			}
			conn.Close()
			return
		}
		cmd := exec.Command("/tmp/kiki-remote-run")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/tmp", "KIKI_REMOTE_HOSTS=/tmp/hosts.yml", "KIKI_REMOTE_INVENTORY=lab", "KIKI_REMOTE_GROUP=web"}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = ch, ch, ch.Stderr()
		var code uint32
		if cmd.Run() != nil {
			code = 1
		}
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
		ch.Close()
		server.Wait()
		return
	}
}

func testRunnerPair(t *testing.T, a *accounts, h http.Handler, binDir string, request func(string, string, string, int) map[string]any) {
	dir := os.Getenv("KIKI_TEST_PAIR")
	if dir == "" {
		t.Skip("requires two disposable test peers")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 450*time.Second)
	defer cancel()
	t.Setenv("PATH", strings.TrimPrefix(os.Getenv("PATH"), binDir+":"))
	t.Setenv("KIKI_RUNNER_SSH_CONFIG", filepath.Join(dir, "config"))
	t.Setenv("KIKI_RUNNER_ENTRYPOINT", "kiki-remote-run")
	t.Setenv("KIKI_RUNNER_ROUTES", `{"lab/web":{"pool":"pair","peers":{"PAIR_A":"pair-a","PAIR_B":"pair-b"}}}`)
	t.Setenv("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook")
	t.Setenv("ANSIBLE_LINT_BIN", "ansible-lint")
	t.Setenv("KIKI_VAULT_FILES", "")
	beat := func(name string) {
		token, err := randomHex(24)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("KIKI_PEER_TOKEN_"+name, token)
		sample, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/runners/peers", strings.NewReader(string(sample)))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	const count = 12
	var jobs []string
	for i := 0; i < count; i++ {
		job := request("POST", "/api/jobs/builder", `{"title":"isolated pair","inventory":"lab","group":"web","blocks":[{"module":"ping"}]}`, 201)["job_id"].(string)
		jobs = append(jobs, job)
		request("POST", "/api/jobs/"+job+"/validate", "", 200)
	}
	if os.Getenv("KIKI_PAIR_RESET") == "1" {
		beat("PAIR_A")
		base := "/api/jobs/" + jobs[0]
		if row := request("POST", base+"/dryrun", "", 200); row["status"] != "DRYRUN_FAILED" {
			t.Fatal("TCP reset not recorded", row["status"])
		}
		var failures int
		if err := a.roles.QueryRow(ctx, "SELECT count(*) FROM runner_queue WHERE job_id=$1 AND peer='PAIR_A' AND state='DRYRUN_FAILED' AND finished_at IS NOT NULL", jobs[0]).Scan(&failures); err != nil || failures != 1 {
			t.Fatal("failed slot not released", failures, err)
		}
		log, err := os.ReadFile(filepath.Join(os.Getenv("DATA_DIR"), "jobs", jobs[0], "dryrun.log"))
		if err != nil || !strings.Contains(string(log), "exit status 255") {
			t.Fatal("expected SSH transport failure", err, string(log))
		}
		t.Log("A TCP reset, SSH exit 255, failed slot released", jobs[0])
		request("POST", base+"/validate", "", 200)
	}
	batch := func(op string) {
		done := make(chan string, len(jobs))
		for _, job := range jobs {
			go func() {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/jobs/"+job+"/"+op, nil).WithContext(ctx))
				var row jobRecord
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &row) != nil || row.Status != map[string]string{"dryrun": "DRYRUN_OK", "run": "SUCCESS"}[op] {
					done <- fmt.Sprintf("%s %s HTTP %d %s", job, op, rec.Code, row.Status)
					return
				}
				log, err := os.ReadFile(filepath.Join(os.Getenv("DATA_DIR"), "jobs", job, op+".log"))
				if err != nil || !strings.Contains(string(log), "changed=0") || !strings.Contains(string(log), "failed=0") || !strings.Contains(string(log), "ok=1") {
					done <- "missing Ansible recap " + job
					return
				}
				done <- ""
			}()
		}
		if op == "run" {
			for {
				var running, queued int
				if err := a.roles.QueryRow(ctx, "SELECT count(*) FILTER(WHERE state='RUNNING'),count(*) FILTER(WHERE state='QUEUED') FROM runner_queue WHERE remote_pool='pair' AND operation='run'").Scan(&running, &queued); err != nil {
					t.Fatal(err)
				}
				if running == 2 && queued == count-2 {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("no concurrent claims")
				case <-time.After(20 * time.Millisecond):
				}
			}
			if _, err := a.roles.Exec(ctx, "UPDATE runner_peers SET heartbeat=now()-interval '91 seconds' WHERE name='PAIR_A'"); err != nil {
				t.Fatal(err)
			}
		}
		for range jobs {
			if msg := <-done; msg != "" {
				t.Error(msg)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
		var n, unique, first, overlap int
		err := a.roles.QueryRow(ctx, `WITH q AS (SELECT * FROM runner_queue WHERE remote_pool='pair' AND operation=$1 AND state<>'DRYRUN_FAILED')
   SELECT count(*),count(distinct job_id),count(*) FILTER(WHERE peer='PAIR_A'),
   (SELECT count(*) FROM q x JOIN q y ON x.peer<>y.peer AND x.started_at<y.finished_at AND y.started_at<x.finished_at) FROM q`, op).Scan(&n, &unique, &first, &overlap)
		t.Log(op, "A", first, "B", n-first, "unique", unique, "overlap", overlap)
		if err != nil || n != count || unique != count || overlap == 0 || op == "run" && first != 1 {
			t.Fatal("unexpected assignment", err)
		}
	}
	beat("PAIR_A")
	beat("PAIR_B")
	batch("dryrun")
	for _, job := range jobs {
		request("POST", "/api/jobs/"+job+"/approve", "", 200)
	}
	beat("PAIR_A")
	beat("PAIR_B")
	batch("run")
	beat("PAIR_A")
	var active int
	if err := a.roles.QueryRow(ctx, "SELECT count(*) FROM runner_peers WHERE pool='pair' AND heartbeat>now()-interval '90 seconds'").Scan(&active); err != nil || active != 2 {
		t.Fatal("peer recovery", active, err)
	}
	var collisions int
	if err := a.roles.QueryRow(ctx, "SELECT count(*) FROM runner_queue x JOIN runner_queue y ON x.id<y.id AND x.peer=y.peer AND x.started_at<y.finished_at AND y.started_at<x.finished_at WHERE x.remote_pool='pair'").Scan(&collisions); err != nil || collisions != 0 {
		t.Fatal("double booking", collisions, err)
	}
	t.Log("recovered peers", active, "double bookings", collisions)
}
