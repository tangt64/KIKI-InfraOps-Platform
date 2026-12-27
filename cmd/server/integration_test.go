package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNativeWorkflow(t *testing.T) {
	dsn := os.Getenv("KIKI_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set KIKI_TEST_POSTGRES_URL for integration test")
	}
	ctx := t.Context()
	admin, err := database(ctx, dsn)
	if err != nil || admin == nil {
		t.Fatal("invalid test database")
	}
	defer admin.Close()
	suffix, err := randomHex(6)
	if err != nil {
		t.Fatal(err)
	}
	schema := "kiki_test_" + suffix
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	config := admin.Config()
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Setenv("RAG_BACKEND", "json")
	if err = migrateNative(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err = migrateNative(ctx, pool); err != nil {
		t.Fatal("migration must be repeatable", err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO nodes(node_id,inventory,hostname,address,groups,enabled,health_status) VALUES('missing:test','missing','test','test','[]',true,'unknown')`)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"app/templates", "app/static", "web/templates", "apps/kiki-infra-agent/Containers/kiki-web/templates", "apps/kiki-infra-agent/Containers/kiki-web/static"} {
		if err = os.CopyFS(filepath.Join(root, dir), os.DirFS(filepath.Join(repo, dir))); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	t.Setenv("KIKI_AGENT_DB_PATH", filepath.Join(root, "accounts.db"))
	t.Setenv("DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("PLATFORM_REQUIRE_AUTH", "false")
	t.Setenv("ALLOWED_INVENTORIES", "lab")
	for _, key := range []string{"KIKI_WEBHOOK_URL", "KIKI_SLACK_WEBHOOK_URL", "KIKI_TEAMS_WEBHOOK_URL", "KIKI_DISCORD_WEBHOOK_URL", "KIKI_SMTP_ADDR", "KIKI_SMTP_USER", "KIKI_SMTP_PASSWORD"} {
		t.Setenv(key, "")
	}
	t.Setenv("ANSIBLE_EXECUTION_MODE", "native")
	// true is a harmless Ansible substitute for testing claims and persistence.
	stub := filepath.Join(root, "ansible-test-stub")
	if err = os.WriteFile(stub, []byte("#!/bin/sh\nprintf 'test-only execution\\n'\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANSIBLE_PLAYBOOK_BIN", stub)
	t.Setenv("ANSIBLE_LINT_BIN", stub)
	if err = os.MkdirAll("inventories/lab", 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("inventories/lab/hosts.yml", []byte("all:\n  children:\n    web:\n      hosts:\n        local:\n          ansible_host: localhost\n          ansible_user: testuser\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(root, "test-bin")
	if err = os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"ssh":       "#!/bin/sh\ncase \"$*\" in *JOURNAL_READ_OK*) printf JOURNAL_READ_OK;; *MemAvailable*) printf '{\"load\":1,\"cpus\":4,\"memory\":20,\"disk\":90,\"failed_count\":0,\"failed_services\":[]}';; *) printf '2026-12-01T10:00:00Z testhost ERROR connection timeout\\n';; esac\n",
		"kubectl":   "#!/bin/sh\nprintf 'test-node Ready\\n'\n",
		"openstack": "#!/bin/sh\nprintf 'openstack test-version\\n'\n",
	} {
		if err = os.WriteFile(filepath.Join(binDir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("WORK_DIR", filepath.Join(root, "work"))
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			writeJSON(w, 200, map[string]any{"data": []map[string]string{{"id": "test"}}})
			return
		}
		var input map[string]any
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			w.WriteHeader(400)
			return
		}
		content := `{"summary":"test","playbook_yaml_lines":["- hosts: web","  gather_facts: false","  tasks:","    - ansible.builtin.debug:","        msg: test"]}`
		encoded, _ := json.Marshal(input)
		if strings.Contains(string(encoded), "반드시 한국어 문장으로") {
			content = "상태: 테스트 노드가 준비되었습니다. 근거: 조회 결과입니다."
		}
		if strings.Contains(string(encoded), "retry-fixture") && !strings.Contains(string(encoded), "previous candidate failed validation") {
			content = `{"summary":"bad","playbook_yaml_lines":["- hosts: all","  tasks:","    - ansible.builtin.debug:","        msg: test"]}`
		}
		if strings.Contains(string(encoded), "Choose at most one follow-up tool") {
			content = `{"tool":"journal","summary":"disk warning needs logs"}`
		}
		if strings.Contains(string(encoded), "Assess current observations") {
			content = `{"verdict":"normal","summary":"observations available","next_checks":["disk usage"]}`
		}
		if input["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": content}}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
			return
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	}))
	defer mock.Close()
	t.Setenv("LLM_BASE_URL", mock.URL+"/v1")
	t.Setenv("LLM_MODEL", "test")
	a, err := openAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	server := httptest.NewServer(a.nativeHandler(http.NotFoundHandler()))
	defer server.Close()
	request := func(method, path, body string, expected int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		server.Config.Handler.ServeHTTP(rec, r)
		if rec.Code != expected {
			t.Fatalf("%s %s status %d: %s", method, path, rec.Code, rec.Body.String())
		}
		var result map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &result)
		return result
	}
	request("PUT", "/api/settings/roles", `{"username":"test","role":"viewer"}`, 200)
	request("GET", "/api/settings/roles", "", 200)
	request("POST", "/api/nodes/sync", "", 200)
	request("GET", "/api/nodes", "", 200)
	request("GET", "/api/nodes/lab:local", "", 200)
	probe := request("POST", "/api/nodes/lab:local/ssh/test", `{"auth_mode":"controller_key"}`, 200)
	if probe["ok"] != true {
		t.Fatal(probe)
	}
	journal := request("POST", "/api/nodes/lab:local/ssh/collect", `{"auth_mode":"controller_key","hours":1,"lines":10}`, 200)
	if journal["ok"] != true || journal["line_count"] != float64(1) {
		t.Fatal(journal)
	}
	request("GET", "/api/jobs/"+journal["job_id"].(string)+"/logs/analysis", "", 200)
	request("POST", "/api/v1/k8s/clusters", `{"name":"test-cluster","kubeconfig_content":"apiVersion: v1\nkind: Config\nclusters: []\n","namespace":"test"}`, 200)
	request("GET", "/api/v1/k8s/clusters", "", 200)
	request("GET", "/api/v1/k8s/status", "", 200)
	diagnostic := request("POST", "/api/v1/k8s/analyze", `{"cluster_name":"test-cluster","prompt":"test","include_snapshot":true}`, 200)
	if diagnostic["analysis_error"] != "" || len(diagnostic["snapshot"].(map[string]any)["checks"].([]any)) != 7 {
		t.Fatal(diagnostic)
	}
	request("POST", "/api/v1/openstack/clouds", `{"name":"test-cloud","clouds_content":"clouds: {}\n"}`, 200)
	request("GET", "/api/v1/openstack/clouds", "", 200)
	request("GET", "/api/v1/openstack/status", "", 200)
	request("POST", "/api/v1/logops/servers", `{"name":"test-server","host":"127.0.0.1","username":"testuser","inventory":"lab","group_name":"web"}`, 200)
	request("GET", "/api/v1/logops/servers", "", 200)
	generated := request("POST", "/api/v1/inventories/generated", `{"inventory":"lab","group_name":"web"}`, 200)
	if generated["server_count"] != float64(1) || !strings.Contains(generated["content"].(string), "test-server") {
		t.Fatal(generated)
	}
	request("GET", "/api/v1/inventories/generated", "", 200)
	request("POST", "/api/monitoring/missing:test/run", "", 200)
	request("POST", "/api/monitoring/missing:test/run", "", 409)
	if err = monitorTick(ctx, pool); err != nil {
		t.Fatal(err)
	}
	request("GET", "/api/monitoring", "", 200)
	request("GET", "/api/monitoring/missing:test/runs", "", 200)
	request("POST", "/api/monitoring/lab:local/run", "", 200)
	if err = monitorTick(ctx, pool); err != nil {
		t.Fatal(err)
	}
	monitored := request("GET", "/api/monitoring/lab:local/runs", "", 200)
	result := monitored["runs"].([]any)[0].(map[string]any)["result"].(map[string]any)
	if result["health"] != "warning" || result["ai"] != "completed" || result["journal"] == nil {
		t.Fatal(result)
	}
	request("GET", "/api/prompt/status", "", 200)
	request("POST", "/api/prompt/run", `{"prompt":"test"}`, 200)
	created := request("POST", "/api/jobs", `{"title":"test","inventory":"lab","group_name":"web","prompt":"test"}`, 201)
	retried := request("POST", "/api/jobs", `{"title":"retry-fixture","inventory":"lab","group_name":"web","prompt":"retry-fixture"}`, 201)
	attempts, readErr := os.ReadFile(filepath.Join(root, "data", "jobs", retried["job_id"].(string), "generation_attempts.json"))
	if readErr != nil || !strings.Contains(string(attempts), `"valid": false`) || !strings.Contains(string(attempts), `"valid": true`) {
		t.Fatalf("retry evidence: %s %v", attempts, readErr)
	}
	id := created["job_id"].(string)
	base := "/api/jobs/" + id
	request("POST", base+"/run", "", 400)
	if result := request("POST", base+"/validate", "", 200); result["status"] != "VALIDATED" {
		t.Fatal(result)
	}
	if result := request("POST", base+"/dryrun", "", 200); result["status"] != "DRYRUN_OK" {
		t.Fatal(result)
	}
	request("POST", base+"/approve", "", 200)
	request("POST", base+"/run/stream", "", 200)
	if result := request("GET", base, "", 200); result["status"] != "SUCCESS" {
		t.Fatal(result)
	}
	request("GET", "/health/ready", "", 200)
	if _, err = pool.Exec(ctx, `INSERT INTO collection_runs(collection_id,inventory,status) VALUES('test-collection','lab','completed'); INSERT INTO node_snapshots(node_id,collection_id,collected_at) VALUES('lab:local','test-collection',now());`); err != nil {
		t.Fatal(err)
	}
	collection := request("GET", "/api/collections/test-collection", "", 200)
	t.Setenv("PROMETHEUS_BASE_URL", "")
	analysis := request("POST", "/api/nodes/lab:local/analyze", `{"analysis_goal":"test"}`, 200)
	if analysis["status"] != "completed" {
		t.Fatal(analysis)
	}
	agent := request("POST", "/api/agents/run", fmt.Sprintf(`{"question":"Check job policy","job_id":%q,"tool":"playbook_policy"}`, id), 200)
	if agent["status"] != "completed" {
		t.Fatal(agent)
	}
	request("GET", "/api/agents/runs", "", 200)
	if nodes, ok := collection["nodes"].([]any); !ok || len(nodes) != 1 {
		t.Fatal(collection)
	}
	artifactDir := filepath.Join(root, "data", "jobs", id)
	if err = os.WriteFile(filepath.Join(artifactDir, "test-evidence.log"), []byte("ERROR connection timeout token=secret-test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	report := request("GET", base+"/logs/analysis", "", 200)
	if report["status"] != "needs_attention" {
		t.Fatal(report)
	}
	rag := request("GET", base+"/logs/rag-context", "", 200)
	if rag["context_available"] != true || !strings.Contains(rag["context"].(string), "connection timeout") || strings.Contains(rag["context"].(string), "secret-test") {
		t.Fatal(rag)
	}
	quality := request("GET", "/api/autonomy/jobs/"+id+"/quality", "", 200)
	if quality["status"] == nil {
		t.Fatal(quality)
	}
	incident := request("POST", "/api/autonomy/incidents/analyze", fmt.Sprintf(`{"job_id":%q,"source":"job","autonomous":true}`, id), 200)
	if incident["status"] != "analyzed" || incident["autonomous_requested"] != false || incident["execution"].(map[string]any)["attempted"] != false {
		t.Fatal(incident)
	}
	retrieved := request("POST", "/api/agents/run", fmt.Sprintf(`{"question":"connection timeout","job_id":%q,"tool":"rag_search"}`, id), 200)
	if retrieved["status"] != "completed" {
		t.Fatal(retrieved)
	}
	template := request("POST", "/api/job-templates", fmt.Sprintf(`{"job_id":%q,"name":"reusable test"}`, id), 201)
	templateID := template["id"].(string)
	t.Run("webhook delivery", func(t *testing.T) {
		var key string
		var count int
		receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/events" || r.Header.Get("Authorization") != "Bearer test-only" {
				t.Error("unexpected destination or auth")
				w.WriteHeader(400)
				return
			}
			var payload map[string]any
			if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 5 || payload["kind"] != "dryrun" || payload["status"] != "DRYRUN_OK" {
				t.Error("unexpected payload")
			}
			current := r.Header.Get("Idempotency-Key")
			if current == "" || key != "" && current != key {
				t.Error("incorrect delivery key")
			}
			key = current
			count++
			switch count {
			case 1:
				w.WriteHeader(503)
			case 2:
				http.Redirect(w, r, "/wrong", 307)
			default:
				w.WriteHeader(204)
			}
		}))
		defer receiver.Close()
		t.Setenv("KIKI_WEBHOOK_URL", receiver.URL+"/events")
		t.Setenv("KIKI_WEBHOOK_TOKEN", "test-only")
		job := request("POST", "/api/job-templates/"+templateID+"/launch", "", 201)["job_id"].(string)
		request("POST", "/api/jobs/"+job+"/validate", "", 200)
		request("POST", "/api/jobs/"+job+"/dryrun", "", 200)
		send := func(want bool) {
			t.Helper()
			sent, e := noticeChannels()[0].deliver(ctx, pool, *receiver.Client())
			if e != nil || sent != want {
				t.Fatal(sent, e)
			}
		}
		send(true)
		send(false)
		for i := 0; i < 2; i++ {
			if _, e := pool.Exec(ctx, "UPDATE webhook_events SET due=now() WHERE resource=$1", job); e != nil {
				t.Fatal(e)
			}
			send(true)
		}
		send(false)
		stats := request("GET", "/api/settings/webhook", "", 200)
		if stats["delivered"] != float64(1) || count != 3 {
			t.Fatal(stats, count)
		}
		if _, e := pool.Exec(ctx, "INSERT INTO webhook_events(destination,kind,resource,status,attempts) VALUES($1,'dryrun',$2,'DRYRUN_OK',4)", noticeChannels()[0].key(), job); e != nil {
			t.Fatal(e)
		}
		t.Setenv("KIKI_WEBHOOK_URL", receiver.URL+"/other")
		send(false)
		t.Setenv("KIKI_WEBHOOK_URL", receiver.URL+"/events")
		receiver.Close()
		send(true)
		if request("GET", "/api/settings/webhook", "", 200)["failed"] != float64(1) {
			t.Fatal("missing failed event")
		}
	})
	t.Run("chat notifications", func(t *testing.T) {
		job := request("POST", "/api/job-templates/"+templateID+"/launch", "", 201)["job_id"].(string)
		request("POST", "/api/jobs/"+job+"/validate", "", 200)
		receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var data map[string]any
			if r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&data) != nil {
				t.Error("token leak or invalid payload")
				w.WriteHeader(400)
				return
			}
			switch r.URL.Path {
			case "/slack":
				if data["mrkdwn"] != false || !strings.Contains(fmt.Sprint(data["text"]), job) {
					t.Error(data)
				}
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(429)
			case "/discord":
				if !strings.Contains(fmt.Sprint(data["content"]), job) || fmt.Sprint(data["allowed_mentions"]) != "map[parse:[]]" {
					t.Error(data)
				}
				w.WriteHeader(204)
			case "/teams":
				if data["type"] != "message" || !strings.Contains(fmt.Sprint(data["attachments"]), "AdaptiveCard") || !strings.Contains(fmt.Sprint(data["attachments"]), job) {
					t.Error(data)
				}
				w.WriteHeader(202)
			default:
				t.Error("wrong route")
			}
		}))
		defer receiver.Close()
		t.Setenv("KIKI_SLACK_WEBHOOK_URL", receiver.URL+"/slack")
		t.Setenv("KIKI_DISCORD_WEBHOOK_URL", receiver.URL+"/discord")
		t.Setenv("KIKI_TEAMS_WEBHOOK_URL", receiver.URL+"/teams")
		t.Setenv("KIKI_WEBHOOK_TOKEN", "generic-only")
		request("POST", "/api/jobs/"+job+"/dryrun", "", 200)
		for _, channel := range noticeChannels()[1:] {
			if sent, e := channel.deliver(ctx, pool, *receiver.Client()); e != nil || !sent {
				t.Fatal(channel.name, e)
			}
		}
		var delayed bool
		if err := pool.QueryRow(ctx, "SELECT due>now()+interval '110 seconds' FROM webhook_events WHERE resource=$1 AND response_code=429", job).Scan(&delayed); err != nil || !delayed {
			t.Fatal(err, delayed)
		}
		stats := request("GET", "/api/settings/webhook", "", 200)
		if stats["pending"] != float64(1) || stats["delivered"] != float64(2) || len(stats["channels"].([]any)) != 3 || strings.Contains(fmt.Sprint(stats), receiver.URL) {
			t.Fatal(stats)
		}
	})
	t.Run("smtp queue", func(t *testing.T) {
		channel, messages := smtpFixture(t)
		job := request("POST", "/api/job-templates/"+templateID+"/launch", "", 201)["job_id"].(string)
		request("POST", "/api/jobs/"+job+"/validate", "", 200)
		request("POST", "/api/jobs/"+job+"/dryrun", "", 200)
		send := func() string {
			if sent, err := channel.deliver(ctx, pool, http.Client{}); err != nil || !sent {
				t.Fatal(sent, err)
			}
			select {
			case msg := <-messages:
				checkMail(t, msg, job)
				return msg
			case <-time.After(time.Second):
				t.Fatal("no mail received")
				return ""
			}
		}
		first := send()
		stats := request("GET", "/api/settings/webhook", "", 200)
		if stats["pending"] != float64(1) || strings.Contains(fmt.Sprint(stats), "example.invalid") {
			t.Fatal(stats)
		}
		if _, err := pool.Exec(ctx, "UPDATE webhook_events SET due=now() WHERE resource=$1", job); err != nil {
			t.Fatal(err)
		}
		if send() != first {
			t.Fatal("message changed on retry")
		}
		if request("GET", "/api/settings/webhook", "", 200)["delivered"] != float64(1) {
			t.Fatal("mail was not accepted")
		}
	})
	t.Run("web git sync", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git missing")
		}
		dir := t.TempDir()
		git := func(args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			if err := cmd.Run(); err != nil {
				t.Fatal(err)
			}
		}
		git("init", "-q")
		git("remote", "add", "origin", dir)
		if err := os.WriteFile(filepath.Join(dir, "check.yml"), []byte("title: sync\nblocks:\n  - module: ping\n"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "check.yml")
		commit := func() {
			git("-c", "user.name=QA", "-c", "user.email=qa@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture", "--allow-empty")
		}
		commit()
		t.Setenv("KIKI_GIT_PROJECTS", fmt.Sprintf(`{"qa":{"repo":%q,"remote":"origin","ref":"HEAD","file":"check.yml"}}`, dir))
		const endpoint = "/api/builder/git"
		const body = `{"project":"qa","inventory":"lab","group":"qa","pin":""}`
		request("POST", endpoint, strings.Replace(body, "qa", "missing", 1), 404)
		p := request("POST", endpoint, body, 200)
		if !strings.Contains(p["yaml"].(string), "ansible.builtin.ping") {
			t.Fatal(p)
		}
		pinned := strings.Replace(body, `"pin":""`, fmt.Sprintf(`"pin":%q`, p["commit"]), 1)
		saved := request("POST", endpoint, pinned, 201)
		if saved["id"] == nil {
			t.Fatal(saved)
		}
		commit()
		request("POST", endpoint, pinned, 409)
		t.Setenv("KIKI_GIT_PROJECTS", fmt.Sprintf(`{"qa":{"repo":%q,"remote":"origin","ref":"HEAD","file":"check.yml","auto":{"owner":"development","inventory":"lab","group":"qa","seconds":60}}}`, dir))
		sources, e := gitSources()
		if e != nil {
			t.Fatal(e)
		}
		tick := func(want string) any {
			t.Helper()
			if _, e := pool.Exec(ctx, "UPDATE git_sync_state SET next_at=now() WHERE project='qa'"); e != nil {
				t.Fatal(e)
			}
			done := make(chan error, 2)
			for range 2 {
				go func() { done <- a.syncProject(ctx, "qa", sources["qa"]) }()
			}
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			status := request("GET", endpoint+"?status=qa", "", 200)
			if status["status"] != want {
				t.Fatal(status)
			}
			return status["revision"]
		}
		first := tick("updated")
		if first == nil || tick("unchanged") != first {
			t.Fatal("duplicate revision")
		}
		commit()
		second := tick("updated")
		if second == first {
			t.Fatal("missed commit")
		}
		if e := os.WriteFile(filepath.Join(dir, "check.yml"), []byte("title: invalid\nblocks:\n  - module: unknown_block\n"), 0600); e != nil {
			t.Fatal(e)
		}
		git("add", "check.yml")
		commit()
		if tick("invalid") != second {
			t.Fatal("bad commit replaced last good revision")
		}
		t.Setenv("KIKI_INVENTORY_TEAMS", "{}")
		if tick("denied") != second {
			t.Fatal("policy ignored")
		}
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM activity_logs WHERE action='git.sync'").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		if os.Getenv("KIKI_TEST_GIT_TIMER") == "1" {
			t.Setenv("KIKI_INVENTORY_TEAMS", "")
			git("checkout", "HEAD~1", "--", "check.yml")
			commit()
			if _, e := pool.Exec(ctx, "UPDATE git_sync_state SET next_at=now() WHERE project='qa'"); e != nil {
				t.Fatal(e)
			}
			timerCtx, stop := context.WithTimeout(ctx, 100*time.Second)
			done := make(chan struct{})
			go func() { defer close(done); a.runGitSync(timerCtx) }()
			defer func() { stop(); <-done }()
			waitForChange := func(prev any) any {
				for timerCtx.Err() == nil {
					status := request("GET", endpoint+"?status=qa", "", 200)
					if status["status"] == "updated" && status["revision"] != prev {
						t.Log("automatic revision", status["revision"], status["checked"])
						return status["revision"]
					}
					time.Sleep(time.Second)
				}
				t.Fatal("automatic sync timed out")
				return nil
			}
			third := waitForChange(second)
			commit()
			waitForChange(third)
		}
		t.Run("push delivery", func(t *testing.T) {
			t.Setenv("KIKI_INVENTORY_TEAMS", "")
			git("checkout", "-b", "qa-events")
			if err := os.WriteFile(filepath.Join(dir, "check.yml"), []byte("title: push\nblocks:\n  - module: ping\n"), 0600); err != nil {
				t.Fatal(err)
			}
			git("add", "check.yml")
			commit()
			key := strings.Repeat("q", 40)
			t.Setenv("KIKI_GIT_PUSH_QA", key)
			for _, provider := range []string{"github", "gitlab"} {
				t.Setenv("KIKI_GIT_PROJECTS", fmt.Sprintf(`{"qa":{"repo":%q,"remote":"origin","ref":"qa-events","file":"check.yml","auto":{"owner":"development","inventory":"lab","group":"qa","seconds":3600},"push":{"provider":%q,"repository":"qa/project","key":"QA"}}}`, dir, provider))
				cfg, _ := gitSources()
				sync := func() {
					if err := a.syncProject(ctx, "qa", cfg["qa"]); err != nil {
						t.Fatal(err)
					}
				}
				sync()
				before := request("GET", endpoint+"?status=qa", "", 200)["revision"]
				commit()
				deliver := func(branch, repo, secret string, want int) {
					t.Helper()
					raw := fmt.Sprintf(`{"ref":"refs/heads/%s","after":"%s","repository":{"full_name":%q},"project":{"path_with_namespace":%q}}`, branch, strings.Repeat("b", 40), repo, repo)
					req := httptest.NewRequest("POST", "/api/events/git?project=qa", strings.NewReader(raw))
					if provider == "github" {
						mac := hmac.New(sha256.New, []byte(secret))
						mac.Write([]byte(raw))
						req.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
						req.Header.Set("X-GitHub-Event", "push")
					} else {
						req.Header.Set("X-Gitlab-Token", secret)
						req.Header.Set("X-Gitlab-Event", "Push Hook")
					}
					rec := httptest.NewRecorder()
					server.Config.Handler.ServeHTTP(rec, req)
					if rec.Code != want {
						t.Fatal(provider, rec.Code, rec.Body.String())
					}
				}
				deliver("qa-events", "qa/project", "wrong", 401)
				deliver("other", "qa/project", key, 200)
				deliver("qa-events", "qa/other", key, 200)
				sync()
				if request("GET", endpoint+"?status=qa", "", 200)["revision"] != before {
					t.Fatal("ignored event triggered fetch")
				}
				deliver("qa-events", "qa/project", key, 202)
				deliver("qa-events", "qa/project", key, 200)
				sync()
				got := request("GET", endpoint+"?status=qa", "", 200)
				if got["status"] != "updated" || got["revision"] == before || got["push_pending"] != false || got["commit"] == strings.Repeat("b", 40) {
					t.Fatal(provider, got)
				}
			}
		})
	})
	t.Run("incident recovery", func(t *testing.T) {
		const api = "/api/autonomy/incidents/"
		analyze := func(job any) map[string]any {
			return request("POST", api+"analyze", fmt.Sprintf(`{"job_id":%q,"source":"job"}`, job), 200)
		}
		report := analyze(id)
		if report["recovery_templates"] == nil {
			t.Fatal("missing templates")
		}
		body := fmt.Sprintf(`{"incident_id":%q,"template_id":%q}`, report["incident_id"], templateID)
		request("POST", api+"recovery", strings.Replace(body, templateID, "missing", 1), 409)
		job := request("POST", api+"recovery", body, 201)["job_id"]
		if job == nil || request("POST", api+"recovery", body, 200)["job_id"] != job {
			t.Fatal("duplicate recovery")
		}
		baseline := analyze(job)["baseline"].(map[string]any)
		if baseline["source_job"] != id || baseline["execution_status"] != "GENERATED" {
			t.Fatal(baseline)
		}
		rb := request("POST", "/api/job-templates", fmt.Sprintf(`{"job_id":%q,"name":"undo test"}`, id), 201)["id"]
		incident := analyze(id)["incident_id"]
		withRollback := func(value any) string {
			return fmt.Sprintf(`{"incident_id":%q,"template_id":%q,"rollback_template_id":%q}`, incident, templateID, value)
		}
		request("POST", api+"recovery", withRollback(templateID), 409)
		request("POST", api+"recovery", withRollback("missing"), 409)
		source := request("POST", api+"recovery", withRollback(rb), 201)["job_id"].(string)
		request("POST", api+"recovery", withRollback(rb), 200)
		request("POST", api+"recovery", withRollback(""), 409)
		advance := func() map[string]any {
			return request("POST", "/api/workflows", fmt.Sprintf(`{"id":%q}`, "recovery-"+source), 200)["nodes"].([]any)[1].(map[string]any)
		}
		if advance()["state"] != "WAITING" {
			t.Fatal("premature rollback")
		}
		if _, err := pool.Exec(ctx, "UPDATE jobs SET status='FAILED' WHERE job_id=$1", source); err != nil {
			t.Fatal(err)
		}
		draft := advance()
		if draft["state"] != "GENERATED" || draft["job"] == nil || draft["job"] != advance()["job"] || draft["template"] != rb {
			t.Fatal(draft)
		}
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM activity_logs WHERE action='workflow.rollback' AND target=$1 AND job_id=$2", source, draft["job"]).Scan(&count); err != nil || count != 1 {
			t.Fatal(err, count)
		}
	})
	t.Run("bounded retry", func(t *testing.T) {
		body := fmt.Sprintf(`{"name":"retry","nodes":[{"template":%[1]q,"when":"always","retries":1},{"template":%[1]q,"parent":1,"when":"failure"}]}`, templateID)
		flow := request("POST", "/api/workflows", body, 200)
		advance := fmt.Sprintf(`{"id":%q}`, flow["id"])
		next := func() []any { return request("POST", "/api/workflows", advance, 200)["nodes"].([]any) }
		failJob := func(job any) {
			if _, err := pool.Exec(ctx, "UPDATE jobs SET status='FAILED' WHERE job_id=$1", job); err != nil {
				t.Fatal(err)
			}
		}
		first := flow["nodes"].([]any)[0].(map[string]any)["job"]
		failJob(first)
		nodes := next()
		second := nodes[0].(map[string]any)
		if second["job"] == first || second["state"] != "GENERATED" || second["attempts"].([]any)[0] != first || nodes[1].(map[string]any)["state"] != "WAITING" || next()[0].(map[string]any)["job"] != second["job"] {
			t.Fatal(nodes)
		}
		failJob(second["job"])
		nodes = next()
		if nodes[0].(map[string]any)["state"] != "FAILED" || nodes[1].(map[string]any)["state"] != "GENERATED" {
			t.Fatal(nodes)
		}
	})
	t.Run("parallel join", func(t *testing.T) {
		body := fmt.Sprintf(`{"name":"join","nodes":[{"template":%[1]q,"when":"always"},{"template":%[1]q,"when":"always"},{"template":%[1]q,"parent":1,"join":[2],"when":"success"}]}`, templateID)
		flow := request("POST", "/api/workflows", body, 200)
		advance := fmt.Sprintf(`{"id":%q}`, flow["id"])
		next := func() map[string]any {
			return request("POST", "/api/workflows", advance, 200)["nodes"].([]any)[2].(map[string]any)
		}
		for i := 0; i < 2; i++ {
			if next()["state"] != "WAITING" {
				t.Fatal("early join")
			}
			parent := flow["nodes"].([]any)[i].(map[string]any)["job"]
			if _, err := pool.Exec(ctx, "UPDATE jobs SET status='SUCCESS' WHERE job_id=$1", parent); err != nil {
				t.Fatal(err)
			}
		}
		child := next()
		if child["state"] != "GENERATED" || child["job"] == nil || next()["job"] != child["job"] {
			t.Fatal(child)
		}
		restart := fmt.Sprintf(`{"id":%q,"restart_from":2}`, flow["id"])
		request("POST", "/api/workflows", restart, 409)
		if _, err := pool.Exec(ctx, "UPDATE jobs SET status='FAILED' WHERE job_id=$1", child["job"]); err != nil {
			t.Fatal(err)
		}
		t.Setenv("KIKI_INVENTORY_TEAMS", "{}")
		request("POST", "/api/workflows", restart, 403)
		t.Setenv("KIKI_INVENTORY_TEAMS", "")
		fork := request("POST", "/api/workflows", restart, 200)
		request("POST", "/api/workflows", restart, 409)
		nodes := fork["nodes"].([]any)
		kept, fresh, join := nodes[0].(map[string]any), nodes[1].(map[string]any), nodes[2].(map[string]any)
		if kept["retained"] != true || kept["job"] != flow["nodes"].([]any)[0].(map[string]any)["job"] || fresh["state"] != "GENERATED" || fresh["job"] == flow["nodes"].([]any)[1].(map[string]any)["job"] || join["job"] != nil || join["state"] != "WAITING" {
			t.Fatal(nodes)
		}
		if _, err := pool.Exec(ctx, "UPDATE jobs SET status='SUCCESS' WHERE job_id=$1", fresh["job"]); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "UPDATE jobs SET status='FAILED' WHERE job_id=$1", kept["job"]); err != nil {
			t.Fatal(err)
		}
		resumed := request("POST", "/api/workflows", fmt.Sprintf(`{"id":%q}`, fork["id"]), 200)["nodes"].([]any)
		if resumed[0].(map[string]any)["state"] != "SUCCESS" || resumed[2].(map[string]any)["state"] != "GENERATED" || next()["job"] != child["job"] {
			t.Fatal(resumed)
		}
	})
	request("GET", "/api/job-templates", "", 200)
	t.Setenv("KIKI_DEV_TEMPLATE_EVENTS", "true")
	t.Run("workflow incident event", func(t *testing.T) {
		const api = "/api/events/workflows"
		source := request("POST", "/api/workflows", fmt.Sprintf(`{"name":"incident","nodes":[{"template":%[1]q,"when":"always","retries":1},{"template":%[1]q,"when":"failure","parent":1}]}`, templateID), 200)
		body := fmt.Sprintf(`{"workflow_id":%q,"event_id":"alarm-42"}`, source["id"])
		t.Setenv("KIKI_DEV_TEMPLATE_EVENTS", "false")
		request("POST", api, body, 403)
		t.Setenv("KIKI_DEV_TEMPLATE_EVENTS", "true")
		request("POST", api, strings.Replace(body, "{", `{"nodes":[],`, 1), 422)
		t.Setenv("KIKI_INVENTORY_TEAMS", "{}")
		request("POST", api, body, 403)
		t.Setenv("KIKI_INVENTORY_TEAMS", "")
		run := request("POST", api, body, 201)["workflow_id"]
		if run == nil || run == source["id"] || request("POST", api, body, 200)["workflow_id"] != run {
			t.Fatal(run)
		}
		request("POST", api, strings.Replace(body, source["id"].(string), "other", 1), 409)
		var nodes []workflowNode
		if err := pool.QueryRow(ctx, "SELECT nodes FROM ops_workflows WHERE id=$1", run).Scan(&nodes); err != nil || len(nodes) != 2 || nodes[0].State != "GENERATED" || nodes[0].Job == source["nodes"].([]any)[0].(map[string]any)["job"] || nodes[0].Retries != 1 || nodes[1].State != "WAITING" || nodes[1].Job != "" {
			t.Fatal(nodes, err)
		}
	})
	templateEvent := fmt.Sprintf(`{"template_id":%q,"event_id":"test-123"}`, templateID)
	firstEvent := request("POST", "/api/events/templates", templateEvent, 201)
	repeated := request("POST", "/api/events/templates", templateEvent, 200)
	if firstEvent["job_id"] == nil || firstEvent["job_id"] != repeated["job_id"] {
		t.Fatal("duplicate event materialized")
	}
	testID := firstEvent["job_id"].(string)
	t.Run("two SSH peers", func(t *testing.T) { testRunnerPair(t, a, server.Config.Handler, binDir, request) })
	t.Run("dedicated VM runner", func(t *testing.T) {
		entry := os.Getenv("KIKI_TEST_VM_ENTRY")
		if entry == "" {
			t.Skip("dedicated test VM only")
		}
		if !regexp.MustCompile(`^/tmp/kiki-runner-[a-zA-Z0-9]+/kiki-remote-run$`).MatchString(entry) {
			t.Fatal("invalid test entry")
		}
		config := os.Getenv("KIKI_TEST_VM_CONFIG")
		if !filepath.IsAbs(config) {
			t.Fatal("missing SSH test config")
		}
		t.Setenv("PATH", strings.TrimPrefix(os.Getenv("PATH"), binDir+":"))
		t.Setenv("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook")
		t.Setenv("ANSIBLE_LINT_BIN", "ansible-lint")
		t.Setenv("KIKI_RUNNER_ENTRYPOINT", entry)
		t.Setenv("KIKI_RUNNER_SSH_CONFIG", config)
		t.Setenv("KIKI_RUNNER_ROUTES", `{"lab/kiki_go_test":{"pool":"lab","peers":{"VMQA":"vm-qa"}}}`)
		const inventory = "inventories/lab/hosts.yml"
		old, e := os.ReadFile(inventory)
		if e != nil {
			t.Fatal(e)
		}
		defer os.WriteFile(inventory, old, 0600)
		if e = os.WriteFile(inventory, []byte("all:\n  children:\n    kiki_go_test:\n      hosts:\n        example-test-vm: {}\n"), 0600); e != nil {
			t.Fatal(e)
		}
		ssh := func(command string) string {
			out, e := exec.CommandContext(t.Context(), "ssh", "-F", config, "-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "ClearAllForwardings=yes", "vm-qa", command).Output()
			if e != nil {
				t.Fatal(e)
			}
			return strings.TrimSpace(string(out))
		}
		if ssh("hostname") != "example-test-vm.novalocal" {
			t.Fatal("unexpected host")
		}
		sample := ssh("KIKI_RUNNER_NAME=VMQA KIKI_RUNNER_POOL=lab " + filepath.Dir(entry) + "/kiki-agent-qa --snapshot")
		token, e := randomHex(24)
		if e != nil {
			t.Fatal(e)
		}
		t.Setenv("KIKI_PEER_TOKEN_VMQA", token)
		req := httptest.NewRequest("POST", "/api/runners/peers", strings.NewReader(sample))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Config.Handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatal("VM heartbeat rejected")
		}
		t.Log(sample)
		job := request("POST", "/api/jobs/builder", `{"title":"VM QA","inventory":"lab","group":"kiki_go_test","blocks":[{"module":"ping"}]}`, 201)["job_id"].(string)
		for i, op := range []string{"validate", "dryrun", "approve", "run"} {
			state := request("POST", "/api/jobs/"+job+"/"+op, "", 200)["status"]
			t.Log(op, state)
			if state != []string{"VALIDATED", "DRYRUN_OK", "APPROVED", "SUCCESS"}[i] {
				t.Fatal(state)
			}
			if op == "run" || op == "dryrun" {
				log, e := os.ReadFile(filepath.Join(root, "data", "jobs", job, op+".log"))
				for _, expected := range []string{"example-test-vm.novalocal", "ok=1", "changed=0", "failed=0"} {
					if e != nil || !strings.Contains(string(log), expected) {
						t.Fatal("missing VM evidence", expected, e)
					}
				}
				t.Log(string(log))
			}
		}
		var n int
		if e = pool.QueryRow(ctx, "SELECT count(*) FROM runner_queue WHERE job_id=$1 AND peer='VMQA' AND runner IS NULL AND state IN ('DRYRUN_OK','SUCCESS')", job).Scan(&n); e != nil || n != 2 {
			t.Fatal("wrong assignment", n, e)
		}
	})
	// Register after the slow SSH tests so the 90-second heartbeat is fresh.
	t.Setenv("KIKI_PEER_TOKEN_QA", strings.Repeat("a", 32))
	peer := httptest.NewRequest("POST", "/api/runners/peers", strings.NewReader(`{"name":"qa","pool":"lab","cpu":2}`))
	peer.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
	peerResult := httptest.NewRecorder()
	server.Config.Handler.ServeHTTP(peerResult, peer)
	if peerResult.Code != 200 {
		t.Fatal("heartbeat failed", peerResult.Code)
	}
	var peers int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM runner_peers WHERE name='QA' AND pool='lab'").Scan(&peers); err != nil || peers != 1 {
		t.Fatal("missing heartbeat", err)
	}
	route := runnerRoute{Pool: "lab", Peers: map[string]string{"QA": "qa-ssh"}}
	// A preceding job restricted to an offline peer must not block QA.
	offline := request("POST", "/api/job-templates/"+templateID+"/launch", "", 201)
	readQueuedJob := func(id string) jobRecord {
		j, err := scanJob(pool.QueryRow(ctx, "SELECT "+jobColumns+" FROM jobs WHERE job_id=$1", id))
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	waiting, err := a.queueJob(ctx, readQueuedJob(offline["job_id"].(string)), "dryrun", "GENERATED", runnerRoute{Pool: "lab", Peers: map[string]string{"OFFLINE": "offline-ssh"}})
	if err != nil {
		t.Fatal(err)
	}
	queue, err := a.queueJob(ctx, readQueuedJob(testID), "dryrun", "GENERATED", route)
	if err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/jobs/"+testID+"/validate", "", 409)
	if peer, err := a.tryRunner(ctx, queue, testID, route); err != nil || peer != "QA" {
		t.Fatal("missing remote assignment", peer, err)
	}
	a.finishRunner(queue, "DRYRUN_OK")
	a.finishRunner(waiting, "FAILED")
	t.Run("resource aware failover", func(t *testing.T) {
		route := runnerRoute{Pool: "isolated", Peers: map[string]string{"PRIMARY": "one", "BACKUP": "two"}, MinMemory: 512, MinDisk: 128}
		if _, err := pool.Exec(ctx, `INSERT INTO runner_peers(name,pool,heartbeat,cpu_count,available_mb,disk_mb,load_one) VALUES
		('PRIMARY','isolated',now()-interval '91 seconds',8,8192,4096,0),('BACKUP','isolated',now(),2,512,128,1)`); err != nil {
			t.Fatal(err)
		}
		enqueue := func(r runnerRoute) (int64, string) {
			job := request("POST", "/api/job-templates/"+templateID+"/launch", "", 201)["job_id"].(string)
			q, e := a.queueJob(ctx, readQueuedJob(job), "dryrun", "GENERATED", r)
			if e != nil {
				t.Fatal(e)
			}
			return q, job
		}
		check := func(q int64, job, expected string) {
			t.Helper()
			if p, e := a.tryRunner(ctx, q, job, route); e != nil || p != expected {
				t.Fatal(p, e, expected)
			}
		}
		big := route
		big.MinMemory++
		q1, j1 := enqueue(big)
		check(q1, j1, "")
		big = route
		big.MinDisk++
		q2, j2 := enqueue(big)
		check(q2, j2, "")
		q3, j3 := enqueue(route)
		check(q3, j3, "BACKUP")
		if _, err := pool.Exec(ctx, `UPDATE runner_peers SET heartbeat=CASE WHEN name='PRIMARY' THEN now() ELSE now()-interval '91 seconds' END WHERE pool='isolated'`); err != nil {
			t.Fatal(err)
		}
		check(q3, j3, "")
		check(q1, j1, "PRIMARY")
		check(q2, j2, "")
		a.finishRunner(q1, "DRYRUN_OK")
		check(q2, j2, "PRIMARY")
		a.finishRunner(q2, "DRYRUN_OK")
		a.finishRunner(q3, "DRYRUN_OK")
	})
	launched := request("POST", "/api/job-templates/"+templateID+"/launch", "", 201)
	if launched["status"] != "GENERATED" || launched["job_id"] == id {
		t.Fatal(launched)
	}
	schedule := request("POST", "/api/job-schedules", fmt.Sprintf(`{"template_id":%q,"next_run":%q,"interval_seconds":0}`, templateID, time.Now().Add(-time.Second).UTC().Format(time.RFC3339)), 201)
	scheduleID := schedule["id"].(string)
	endpoint := "/api/job-schedules/" + scheduleID
	t.Run("calendar", func(t *testing.T) {
		const url = "/api/job-schedules?month=2099-02&timezone=Asia%2FSeoul"
		request("GET", "/api/job-schedules?month=2099-02&timezone=BadZone", "", 422)
		item := request("POST", "/api/job-schedules", fmt.Sprintf(`{"template_id":%q,"next_run":"2099-01-31T15:00:00Z","interval_seconds":3600}`, templateID), 201)
		path := "/api/job-schedules/" + item["id"].(string)
		days := request("GET", url, "", 200)
		if len(days) != 28 || days["2099-02-01"].([]any)[0].(map[string]any)["count"] != float64(24) {
			t.Fatal("Seoul month projection")
		}
		request("PATCH", path, `{"enabled":false}`, 200)
		if len(request("GET", url, "", 200)) != 0 {
			t.Fatal("paused schedule visible")
		}
		request("DELETE", path, "", 200)
	})
	request("PATCH", endpoint, `{"enabled":false}`, 200)
	countJobs := func() int {
		var n int
		if e := pool.QueryRow(ctx, "SELECT count(*) FROM jobs").Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	beforeTick := countJobs()
	if err = scheduleTick(ctx, pool); err != nil || countJobs() != beforeTick {
		t.Fatal("paused schedule", err)
	}
	request("PATCH", endpoint, `{"enabled":true}`, 200)
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() { results <- scheduleTick(ctx, pool) }()
	}
	for i := 0; i < 8; i++ {
		if e := <-results; e != nil {
			t.Fatal(e)
		}
	}
	if err = runScheduler(ctx, pool, true); err != nil || countJobs() != beforeTick+1 {
		t.Fatal("duplicate scheduled job", err)
	}
	request("PATCH", endpoint, `{"enabled":true}`, 409)
	t.Run("schedule failure isolation and cadence", func(t *testing.T) {
		t.Setenv("KIKI_WEBHOOK_URL", "https://127.0.0.1:1/schedule-fixture")
		add := func() string {
			return request("POST", "/api/job-schedules", fmt.Sprintf(`{"template_id":%q,"next_run":%q,"interval_seconds":60}`, templateID, time.Now().UTC().Format(time.RFC3339)), 201)["id"].(string)
		}
		bad, good := add(), add()
		if _, e := pool.Exec(ctx, "UPDATE job_schedules SET expression='bad',next_run=now()-interval '1 day' WHERE id=$1", bad); e != nil {
			t.Fatal(e)
		}
		var due time.Time
		if e := pool.QueryRow(ctx, "UPDATE job_schedules SET next_run=now()-interval '130 seconds' WHERE id=$1 RETURNING next_run", good).Scan(&due); e != nil {
			t.Fatal(e)
		}
		base := countJobs()
		for i := 0; i < 3; i++ {
			if e := scheduleTick(ctx, pool); e != nil {
				t.Fatal(e)
			}
		}
		var paused bool
		if e := pool.QueryRow(ctx, "SELECT NOT enabled AND last_error<>'' FROM job_schedules WHERE id=$1", bad).Scan(&paused); e != nil || !paused {
			t.Fatal("bad schedule not paused", e)
		}
		var next time.Time
		if e := pool.QueryRow(ctx, "SELECT next_run FROM job_schedules WHERE id=$1", good).Scan(&next); e != nil || next.Sub(due) != 180*time.Second || countJobs() != base+1 {
			t.Fatal("missed interval replay or drift", next, due, e)
		}
		var pausedEvents, draftEvents int
		if e := pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE status='PAUSED' AND resource=$1),
 count(*) FILTER(WHERE status='GENERATED' AND resource=(SELECT last_job_id FROM job_schedules WHERE id=$2))
 FROM webhook_events WHERE kind='schedule' AND destination=$3`, bad, good, noticeChannels()[0].key()).Scan(&pausedEvents, &draftEvents); e != nil || pausedEvents != 1 || draftEvents != 1 {
			t.Fatal("schedule notifications", pausedEvents, draftEvents, e)
		}
		request("PATCH", "/api/job-schedules/"+good, `{"enabled":false}`, 200)
	})
	var scheduledJob string
	var scheduleEnabled bool
	if err = pool.QueryRow(ctx, "SELECT last_job_id,enabled FROM job_schedules WHERE id=$1", scheduleID).Scan(&scheduledJob, &scheduleEnabled); err != nil || scheduledJob == "" || scheduleEnabled {
		t.Fatalf("schedule state: %s %v %v", scheduledJob, scheduleEnabled, err)
	}
	if job := request("GET", "/api/jobs/"+scheduledJob, "", 200); job["status"] != "GENERATED" {
		t.Fatal(job)
	}
	request("GET", "/api/job-schedules", "", 200)
	cronID := request("POST", "/api/job-schedules", fmt.Sprintf(`{"template_id":%q,"next_run":%q,"cron":"0 9 * * 1-5","timezone":"Asia/Seoul"}`, templateID, time.Now().UTC().Format(time.RFC3339)), 201)["id"]
	if _, err = pool.Exec(ctx, "UPDATE job_schedules SET next_run=now()-interval '1 minute' WHERE id=$1", cronID); err != nil {
		t.Fatal(err)
	}
	if err = scheduleTick(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var future bool
	if err = pool.QueryRow(ctx, "SELECT enabled AND next_run>now() AND last_job_id<>'' FROM job_schedules WHERE id=$1", cronID).Scan(&future); err != nil || !future {
		t.Fatal("calendar not advanced", err)
	}
	expiredDir := filepath.Join(root, "data", "jobs", "collection-expired")
	if err = os.MkdirAll(expiredDir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO collection_runs(collection_id,inventory,status,artifact_dir,created_at) VALUES('collection-expired','lab','completed',$1,now()-interval '40 days')`, expiredDir); err != nil {
		t.Fatal(err)
	}
	if err = applyCollectionRetention(ctx, pool, 30); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(expiredDir); !os.IsNotExist(err) {
		t.Fatalf("retention artifact: %v", err)
	}
	request("GET", "/api/collections/collection-expired", "", 404)
	request("GET", "/api/collections/test-collection", "", 200)
	for _, path := range []string{"/dashboard", "/main", "/jobs", "/jobs/" + id, "/jobs/" + id + "/logs", "/nodes", "/nodes/lab:local", "/monitoring", "/rag", "/prompt", "/settings", "/agents", "/console/", "/terminal"} {
		rec := httptest.NewRecorder()
		server.Config.Handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") || strings.Contains(rec.Body.String(), "{%") {
			t.Fatalf("page %s status %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	form := url.Values{"prompt": {"test prompt"}, "temperature": {"0.2"}}
	formRequest := httptest.NewRequest("POST", "/prompt", strings.NewReader(form.Encode()))
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formResponse := httptest.NewRecorder()
	server.Config.Handler.ServeHTTP(formResponse, formRequest)
	if formResponse.Code != 200 || !strings.Contains(formResponse.Body.String(), "test prompt") {
		t.Fatalf("prompt form: %d %s", formResponse.Code, formResponse.Body.String())
	}
	form = url.Values{"generation_system_prompt": {"test generation"}, "remediation_system_prompt": {"test remediation"}}
	formRequest = httptest.NewRequest("POST", "/settings/prompts", strings.NewReader(form.Encode()))
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formResponse = httptest.NewRecorder()
	server.Config.Handler.ServeHTTP(formResponse, formRequest)
	if formResponse.Code != 200 || getPrompts().Generation != "test generation" || !strings.Contains(formResponse.Body.String(), "System prompts saved.") {
		t.Fatalf("settings form: %d %s", formResponse.Code, formResponse.Body.String())
	}
	wsCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(wsCtx, strings.Replace(server.URL, "http", "ws", 1)+"/ws/terminal", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var event map[string]any
	if wsjson.Read(wsCtx, conn, &event) != nil || event["event"] != "ready" {
		t.Fatal("terminal did not initialize")
	}
	if err = wsjson.Write(wsCtx, conn, map[string]string{"command": "help"}); err != nil {
		t.Fatal(err)
	}
	for event["event"] != "prompt" {
		if err = wsjson.Read(wsCtx, conn, &event); err != nil {
			t.Fatal(err)
		}
	}
	// Verify the native router enforces the same account role and cookie protections.
	t.Setenv("PLATFORM_REQUIRE_AUTH", "true")
	t.Setenv("PLATFORM_ADMIN_USERS", "native-admin")
	request("POST", "/api/v1/register", `{"username":"native-admin","password":"test-password"}`, 200)
	request("POST", "/api/v1/register", `{"username":"native-viewer","password":"test-password"}`, 200)
	adminToken := request("POST", "/api/v1/login", `{"username":"native-admin","password":"test-password"}`, 200)["access_token"].(string)
	viewerToken := request("POST", "/api/v1/login", `{"username":"native-viewer","password":"test-password"}`, 200)["access_token"].(string)
	authRequest := func(method, path, body, token string, status int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("X-KIKI-USER-TOKEN", token)
		}
		rec := httptest.NewRecorder()
		server.Config.Handler.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
	}
	authRequest("GET", "/api/jobs", "", "", 401)
	authRequest("GET", "/api/jobs", "", viewerToken, 200)
	authRequest("GET", "/api/settings/audit", "", "", 401)
	authRequest("GET", "/api/settings/audit?format=csv", "", viewerToken, 403)
	authRequest("PUT", "/api/settings/roles", `{"username":"native-viewer","role":"operator"}`, viewerToken, 403)
	authRequest("POST", "/api/jobs", `{"title":"test"}`, viewerToken, 403)
	authRequest("PUT", "/api/settings/roles", `{"username":"native-viewer","role":"operator"}`, adminToken, 200)
	t.Run("audit export", func(t *testing.T) {
		const path = "/api/settings/audit"
		authRequest("GET", path, "", viewerToken, 403)
		authRequest("GET", path+"?from=invalid", "", adminToken, 422)
		if _, err := pool.Exec(ctx, `INSERT INTO activity_logs(username,action,target,job_id,status,prompt,detail,user_token_hint,transcript_path)
		SELECT 'qa-audited','qa.test',E'\t=1+1, token=hidden-value','qa-'||n,'ok','hidden-value','hidden-value','hidden-value','hidden-value' FROM generate_series(1,51)n`); err != nil {
			t.Fatal(err)
		}
		fetch := func(q string) string {
			req := httptest.NewRequest("GET", path+q, nil)
			req.Header.Set("X-KIKI-USER-TOKEN", adminToken)
			rec := httptest.NewRecorder()
			server.Config.Handler.ServeHTTP(rec, req)
			body := rec.Body.String()
			if rec.Code != 200 || strings.Contains(body, "hidden-value") || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(rec.Code)
			}
			return body
		}
		var page struct {
			Items []map[string]string
			Next  string
		}
		const query = "?username=qa-audited&action=qa.test&status=ok"
		if json.Unmarshal([]byte(fetch(query)), &page) != nil || len(page.Items) != 50 || page.Next == "" {
			t.Fatal("first page")
		}
		if json.Unmarshal([]byte(fetch(query+"&before="+page.Next)), &page) != nil || len(page.Items) != 1 || page.Items[0]["job_id"] != "qa-1" {
			t.Fatal("last page")
		}
		csv := fetch(query + "&format=csv&job_id=qa-2")
		if !strings.Contains(csv, "' =1+1") || strings.Count(csv, "\r\n") != 2 {
			t.Fatal("CSV escaping or job filter")
		}
		if !strings.Contains(fetch("?action=audit.export"), "native-admin") {
			t.Fatal("missing export record")
		}
		if !strings.Contains(fetch("?action=job.dryrun"), "DRYRUN_OK") {
			t.Fatal("missing dry run record")
		}
	})
	authRequest("POST", "/api/jobs", `{"title":"test"}`, viewerToken, 422)
	legacy := "/api/jobs/" + launched["job_id"].(string)
	authRequest("POST", legacy+"/validate", "", adminToken, 200)
	authRequest("POST", legacy+"/dryrun", "", adminToken, 200)
	authRequest("POST", legacy+"/approve", "", adminToken, 200)
	t.Setenv("KIKI_DUAL_APPROVAL_INVENTORIES", "lab")
	authRequest("POST", legacy+"/run", "", adminToken, 409)
	authRequest("POST", legacy+"/validate", "", adminToken, 200)
	authRequest("POST", legacy+"/dryrun", "", adminToken, 200)
	authRequest("POST", legacy+"/approve", "", adminToken, 202)
	t.Setenv("KIKI_INVENTORY_TEAMS", `{"reviewers":{"members":["native-viewer"],"grants":{"lab":["approve"]}}}`)
	authRequest("POST", legacy+"/approve", "", viewerToken, 409)
	t.Setenv("KIKI_INVENTORY_TEAMS", "")
	authRequest("POST", legacy+"/approve", "", viewerToken, 200)
	authRequest("PUT", "/api/settings/roles", `{"username":"native-viewer","role":"viewer"}`, adminToken, 200)
	authRequest("POST", legacy+"/run", "", adminToken, 409)
	authRequest("PUT", "/api/settings/roles", `{"username":"native-viewer","role":"operator"}`, adminToken, 200)
	authRequest("POST", legacy+"/run", "", adminToken, 200)
	double := "/api/jobs/" + scheduledJob
	t.Setenv("KIKI_INVENTORY_TEAMS", `{"broken":{"members":["native-admin"],"grants":{"lab":["runn"]}}}`)
	authRequest("POST", double+"/validate", "", adminToken, 503)
	t.Setenv("KIKI_INVENTORY_TEAMS", `{"operators":{"members":["native-admin"],"grants":{"lab":["validate","dryrun","run"]}},"reviewers":{"members":["native-admin","native-viewer"],"grants":{"lab":["approve"]}}}`)
	authRequest("POST", double+"/validate", "", viewerToken, 403)
	authRequest("POST", "/api/jobs/builder", `{"title":"test","inventory":"lab","group":"qa","blocks":[{"module":"ping"}]}`, viewerToken, 403)
	authRequest("POST", double+"/dryrun/stream", "", viewerToken, 403)
	authRequest("POST", double+"/server-logs/collect", "", viewerToken, 403)
	authRequest("POST", "/api/v1/run/ansible", `{"mode":"apply","confirm":true,"yaml":"- hosts: localhost"}`, adminToken, 403)
	authRequest("POST", double+"/validate", "", adminToken, 200)
	authRequest("POST", double+"/dryrun", "", adminToken, 200)
	authRequest("POST", double+"/approve", "", adminToken, 202)
	authRequest("POST", double+"/approve", "", adminToken, 409)
	authRequest("POST", double+"/run", "", adminToken, 400)
	authRequest("POST", double+"/approve", "", viewerToken, 200)
	t.Run("revoked while queued", func(t *testing.T) {
		j := readQueuedJob(scheduledJob)
		q, err := a.queueJob(ctx, j, "run", "APPROVED", runnerRoute{})
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("KIKI_INVENTORY_TEAMS", `{"operators":{"members":["native-admin"],"grants":{"lab":["run","approve"]}}}`)
		if runner, err := a.tryRunner(ctx, q, j.ID, runnerRoute{}); runner != "" || err != errApprovalRevoked {
			t.Fatal(runner, err)
		}
		if readQueuedJob(j.ID).Status != "QUEUED" {
			t.Fatal("unexpected dispatch")
		}
		a.finishRunner(q, "FAILED")
		if _, err := pool.Exec(ctx, "UPDATE jobs SET status='APPROVED',updated_at=dual_approved_at WHERE job_id=$1", j.ID); err != nil {
			t.Fatal(err)
		}
	})
	authRequest("POST", double+"/run/stream", "", viewerToken, 403)
	authRequest("POST", double+"/run", "", viewerToken, 403)
	authRequest("POST", double+"/run", "", adminToken, 200)
	var denied int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM activity_logs WHERE username='native-viewer' AND status='denied' AND target='lab'").Scan(&denied); err != nil || denied < 5 {
		t.Fatal("missing team access audit", denied, err)
	}
	t.Setenv("KIKI_INVENTORY_TEAMS", "")
	t.Run("team settings", func(t *testing.T) {
		const endpoint = "/api/settings/teams"
		const body = `{"revision":0,"enabled":true,"teams":{"검토":{"members":["native-viewer"],"grants":{"lab":["approve"]}}}}`
		authRequest("GET", endpoint, "", viewerToken, 403)
		authRequest("PUT", endpoint, body, viewerToken, 403)
		authRequest("GET", endpoint, "", adminToken, 200)
		authRequest("PUT", endpoint, `{"revision":0,"teams":{}}`, adminToken, 422)
		authRequest("PUT", endpoint, body, adminToken, 200)
		authRequest("PUT", endpoint, body, adminToken, 409)
		authRequest("GET", endpoint, "", adminToken, 200)
		authRequest("POST", double+"/run", "", adminToken, 403)
		authRequest("POST", double+"/approve", "", viewerToken, 400)
		t.Setenv("KIKI_INVENTORY_TEAMS", `{}`)
		authRequest("POST", double+"/approve", "", viewerToken, 403)
		authRequest("PUT", endpoint, body, adminToken, 403)
		t.Setenv("KIKI_INVENTORY_TEAMS", "")
		authRequest("PUT", endpoint, `{"revision":1,"enabled":false,"teams":{}}`, adminToken, 200)
		authRequest("POST", double+"/run", "", adminToken, 400)
	})
	authRequest("POST", "/api/builder/revisions", `{"title":"test","inventory":"lab","group":"qa","blocks":[{"module":"ping"}],"dialogue":["password=sensitive"]}`, adminToken, 201)
	var revisionID string
	if err := pool.QueryRow(ctx, "SELECT id::text FROM builder_revisions WHERE owner='native-admin' AND title='test' ORDER BY id DESC LIMIT 1").Scan(&revisionID); err != nil {
		t.Fatal(err)
	}
	authRequest("GET", "/api/builder/revisions?id="+revisionID, "", adminToken, 200)
	authRequest("GET", "/api/builder/revisions?id="+revisionID, "", viewerToken, 404)
	authRequest("GET", "/api/builder/revisions?render=1&id="+revisionID, "", viewerToken, 404)
	authRequest("GET", "/api/builder/revisions?render=1&id="+revisionID, "", adminToken, 200)
	t.Run("git snapshot", func(t *testing.T) {
		const endpoint = "/api/builder/revisions"
		body := `{"title":"Git QA","inventory":"lab","group":"qa","blocks":[{"module":"ping"}],"git_commit":"0123456789012345678901234567890123456789","git_file":"ops/check.yml","dialogue":[]}`
		authRequest("POST", endpoint, strings.Replace(body, "ops/check", "../check", 1), adminToken, 422)
		authRequest("POST", endpoint, body, adminToken, 201)
		var key string
		if err := pool.QueryRow(ctx, "SELECT id::text FROM builder_revisions WHERE owner='native-admin' AND git_file='ops/check.yml'").Scan(&key); err != nil {
			t.Fatal(err)
		}
		authRequest("GET", endpoint+"?source=git", "", adminToken, 200)
		authRequest("GET", endpoint+"?id="+key, "", adminToken, 200)
		authRequest("GET", endpoint+"?id="+key, "", viewerToken, 404)
	})
	var saved string
	if err := pool.QueryRow(ctx, "SELECT dialogue::text FROM builder_revisions WHERE id::text=$1", revisionID).Scan(&saved); err != nil || strings.Contains(saved, "sensitive") {
		t.Fatal("unmasked dialogue", err)
	}
}
