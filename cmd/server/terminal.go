package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type terminalSession struct {
	conn       *websocket.Conn
	transcript *os.File
	ctx        context.Context
}

func (s *terminalSession) event(name string, data map[string]any) {
	data["event"] = name
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	_ = wsjson.Write(ctx, s.conn, data)
	if line, ok := data["line"].(string); ok {
		_, _ = fmt.Fprintln(s.transcript, line)
	}
}

func (s *terminalSession) line(text string) { s.event("stdout", map[string]any{"line": text}) }

// The terminal invokes the same native job endpoint as the browser, including its
// conditional claim, authorization and persistence. Events are translated to the
// established terminal protocol.
type terminalResponse struct {
	session *terminalSession
	header  http.Header
	status  int
	result  int
}

func (w *terminalResponse) Header() http.Header    { return w.header }
func (w *terminalResponse) WriteHeader(status int) { w.status = status }
func (w *terminalResponse) Flush()                 {}
func (w *terminalResponse) Write(data []byte) (int, error) {
	var event map[string]any
	if json.Unmarshal(data, &event) != nil {
		return len(data), nil
	}
	if w.status >= 400 {
		w.result = 2
		w.session.line(fmt.Sprint(event["detail"]))
		return len(data), nil
	}
	switch event["event"] {
	case "ansible_stdout":
		w.session.line(fmt.Sprint(event["line"]))
	case "command_start":
		w.session.event("command_start", map[string]any{"command": event["command"]})
	case "command_complete":
		w.result = 1
		if event["ok"] == true {
			w.result = 0
		}
		if rc, ok := event["return_code"].(float64); ok && rc != 0 {
			w.result = int(rc)
		}
		w.session.event("command_complete", map[string]any{"return_code": w.result, "summary": event["summary"]})
	case "error":
		w.result = 1
		w.session.line(fmt.Sprint(event["message"]))
	}
	return len(data), nil
}

func (a *accounts) terminalCommand(s *terminalSession, r *http.Request, command string) (string, string, int) {
	parts := strings.Fields(command)
	if len(parts) == 0 {
		return "noop", "", 0
	}
	if command == "help" || command == "?" {
		for _, line := range []string{"지원 명령:", "  help", "  ansible --version", "  kubectl version", "  openstack --version", "  job dryrun <job_id>", "  job run <job_id>", "자유 shell은 비활성화되어 있습니다."} {
			s.line(line)
		}
		return "terminal-help", "terminal", 0
	}
	if len(parts) == 3 && parts[0] == "job" && (parts[1] == "dryrun" || parts[1] == "run") && inventoryName.MatchString(parts[2]) {
		req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, "http://localhost/api/jobs/"+parts[2]+"/"+parts[1]+"/stream", nil)
		if err != nil {
			return "terminal-invalid-job", "job", 2
		}
		// A same-origin authenticated WebSocket already proved browser identity.
		req.Header.Set("X-KIKI-USER-TOKEN", cookieValue(r, "kiki_user_token"))
		response := &terminalResponse{session: s, header: make(http.Header), result: 1}
		if !a.serveJobs(response, req) {
			s.line("Job execution unavailable")
			return "terminal-job-" + parts[1], parts[2], 1
		}
		return "terminal-job-" + parts[1], parts[2], response.result
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	action, target := "", ""
	switch strings.Join(parts, " ") {
	case "ansible --version":
		cmd = ansibleCommand(ctx, setting("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook"), "--version")
		action = "terminal-ansible-version"
		target = "ansible"
	case "kubectl version":
		cmd = exec.CommandContext(ctx, "kubectl", "version", "--client=true")
		action = "terminal-kubectl-version"
		target = "k8s"
	case "openstack --version":
		cmd = exec.CommandContext(ctx, "openstack", "--version")
		action = "terminal-openstack-version"
		target = "openstack"
	default:
		s.line("허용되지 않은 명령입니다. help를 입력하세요.")
		return "terminal-denied", "terminal", 126
	}
	s.event("command_start", map[string]any{"command": cmd.Args})
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		s.line("Command unavailable")
		return action, target, 127
	}
	cmd.Stderr = cmd.Stdout
	if cmd.Start() != nil {
		s.line("command not found: " + cmd.Args[0])
		return action, target, 127
	}
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		s.line(scanner.Text())
	}
	if scanner.Err() != nil {
		cancel()
	}
	err = cmd.Wait()
	rc := 0
	if err != nil {
		rc = 1
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() >= 0 {
			rc = cmd.ProcessState.ExitCode()
		}
	}
	s.event("command_complete", map[string]any{"return_code": rc})
	return action, target, rc
}

func (a *accounts) serveTerminal(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.URL.Path != "/ws/terminal" || r.Method != "GET" {
		return false
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return true
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 << 10)
	user, role := "development", "admin"
	if enabled("PLATFORM_REQUIRE_AUTH", "true") {
		user, err = a.identity(r.Context(), cookieValue(r, "kiki_user_token"))
		if err == nil {
			role = a.role(r.Context(), user)
		}
		if err != nil || role != "admin" && role != "operator" {
			_ = wsjson.Write(r.Context(), conn, map[string]any{"event": "error", "message": "Operator role is required"})
			_ = conn.Close(websocket.StatusPolicyViolation, "Operator role is required")
			return true
		}
	}
	id, err := randomHex(12)
	if err != nil {
		return true
	}
	directory := filepath.Join(setting("DATA_DIR", "data"), "terminal-transcripts")
	if os.MkdirAll(directory, 0700) != nil {
		return true
	}
	path := filepath.Join(directory, "terminal-"+id+".log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return true
	}
	defer file.Close()
	session := &terminalSession{conn: conn, transcript: file, ctx: r.Context()}
	session.event("ready", map[string]any{"session_id": id})
	for {
		var input struct {
			Command string `json:"command"`
		}
		if wsjson.Read(r.Context(), conn, &input) != nil {
			return true
		}
		if enabled("PLATFORM_REQUIRE_AUTH", "true") {
			name, err := a.identity(r.Context(), cookieValue(r, "kiki_user_token"))
			if err != nil || name != user {
				_ = conn.Close(websocket.StatusPolicyViolation, "Session expired")
				return true
			}
			role = a.role(r.Context(), user)
			if role != "admin" && role != "operator" {
				_ = conn.Close(websocket.StatusPolicyViolation, "Operator role is required")
				return true
			}
		}
		_, _ = fmt.Fprintln(file, "\n> "+input.Command)
		action, target, rc := a.terminalCommand(session, r, strings.TrimSpace(input.Command))
		status := "completed"
		if rc != 0 {
			status = "failed"
		}
		detail, _ := json.Marshal(map[string]any{"return_code": rc, "session_id": id})
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		_, err := a.roles.Exec(ctx, "INSERT INTO activity_logs(username,user_token_hint,source,action,target,prompt,job_id,status,detail,transcript_path) VALUES($1,'','xterm',$2,$3,$4,'',$5,$6,$7)", user, action, target, input.Command, status, string(detail), path)
		cancel()
		if err != nil {
			session.event("error", map[string]any{"message": "Audit storage unavailable"})
			return true
		}
		session.event("prompt", map[string]any{})
	}
}
