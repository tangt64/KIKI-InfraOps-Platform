package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type sshTarget struct {
	Host, User, KnownHosts string
	Port                   int
}

var sshHostPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.:-]*$`)
var sshUserPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func mergeVars(first, second map[string]any) map[string]any {
	result := map[string]any{}
	for k, v := range first {
		result[k] = v
	}
	for k, v := range second {
		result[k] = v
	}
	return result
}

func findSSHHost(group, inherited map[string]any, hostname string, matches *[]map[string]any) {
	vars, _ := group["vars"].(map[string]any)
	vars = mergeVars(inherited, vars)
	hosts, _ := group["hosts"].(map[string]any)
	if entry, ok := hosts[hostname]; ok {
		hostVars, _ := entry.(map[string]any)
		*matches = append(*matches, mergeVars(vars, hostVars))
	}
	children, _ := group["children"].(map[string]any)
	for _, entry := range children {
		child, _ := entry.(map[string]any)
		findSSHHost(child, vars, hostname, matches)
	}
}

func resolveSSH(inventory, hostname string) (sshTarget, error) {
	target := sshTarget{Host: hostname, Port: 22}
	allowed := false
	for _, name := range inventoryNames() {
		if name == inventory {
			allowed = true
			break
		}
	}
	if !allowed || !inventoryName.MatchString(inventory) || inventory == "." || inventory == ".." {
		return target, errors.New("Inventory not allowed")
	}
	path, err := inventoryPath(inventory)
	if err != nil {
		return target, errors.New("Inventory unavailable")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return target, errors.New("Inventory unavailable")
	}
	var document map[string]any
	if yaml.Unmarshal(content, &document) != nil {
		return target, errors.New("Invalid inventory")
	}
	root, _ := document["all"].(map[string]any)
	matches := []map[string]any{}
	findSSHHost(root, nil, hostname, &matches)
	if len(matches) != 1 {
		return target, errors.New("서버가 삭제됐거나 여러 그룹에 중복되어 있습니다. 등록 정보를 확인하세요.")
	}
	vars := matches[0]
	if value, ok := vars["ansible_host"]; ok && value != nil && value != "" {
		target.Host = fmt.Sprint(value)
	}
	if value, ok := vars["ansible_user"]; ok && value != nil {
		target.User = fmt.Sprint(value)
	}
	if value, ok := vars["ansible_port"]; ok {
		target.Port, err = strconv.Atoi(fmt.Sprint(value))
		if err != nil {
			return target, errors.New("Invalid SSH port")
		}
	}
	if !sshHostPattern.MatchString(target.Host) || !sshUserPattern.MatchString(target.User) || target.Port < 1 || target.Port > 65535 {
		return target, errors.New("Invalid SSH address, user or port")
	}
	if value, ok := vars["kiki_known_hosts_file"]; ok && value != nil && value != "" {
		filename := fmt.Sprint(value)
		if !inventoryName.MatchString(filename) {
			return target, errors.New("Invalid known hosts filename")
		}
		directory := filepath.Dir(path)
		resolved, err := filepath.EvalSymlinks(filepath.Join(directory, filename))
		if err != nil || filepath.Dir(resolved) != directory {
			return target, errors.New("Verified host key file unavailable")
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			return target, errors.New("Verified host key file unavailable")
		}
		target.KnownHosts = resolved
	}
	return target, nil
}

func sshExecute(ctx context.Context, target sshTarget, password, remoteCommand string) (string, error) {
	if len(password) > 1024 || strings.ContainsAny(password, "\r\n\x00") {
		return "", errors.New("Unsupported password format")
	}
	args := []string{"ssh", "-F", "/dev/null", "-T", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=10", "-o", "ConnectionAttempts=1", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2", "-o", "NumberOfPasswordPrompts=1"}
	if target.KnownHosts != "" {
		path := target.KnownHosts
		if runtime.GOOS == "windows" {
			cmd := exec.CommandContext(ctx, "wsl.exe", "-d", setting("ANSIBLE_WSL_DISTRO", "Rocky-9"), "--", "wslpath", "-a", path)
			out, err := cmd.Output()
			if err != nil {
				return "", errors.New("Known hosts path conversion failed")
			}
			path = strings.TrimSpace(string(out))
		}
		args = append(args, "-o", "UserKnownHostsFile="+path)
	}
	if password != "" {
		args = append(args, "-o", "PreferredAuthentications=password", "-o", "PubkeyAuthentication=no")
		args = append([]string{"sshpass", "-d", "0"}, args...)
	} else {
		args = append(args, "-o", "BatchMode=yes", "-o", "PreferredAuthentications=publickey")
	}
	args = append(args, "-p", strconv.Itoa(target.Port), "-l", target.User, target.Host, remoteCommand)
	if runtime.GOOS == "windows" || setting("ANSIBLE_EXECUTION_MODE", "auto") == "wsl" {
		args = append([]string{"wsl.exe", "-d", setting("ANSIBLE_WSL_DISTRO", "Rocky-9"), "--"}, args...)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	if password != "" {
		cmd.Stdin = strings.NewReader(password + "\n")
	}
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", errors.New("SSH 요청 시간이 초과됐습니다.")
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			stderr := strings.ToLower(string(exit.Stderr))
			if strings.Contains(stderr, "host key") || exit.ExitCode() == 6 || exit.ExitCode() == 7 {
				return "", errors.New("호스트 키가 미등록 또는 변경됐습니다.")
			}
			if strings.Contains(stderr, "permission denied") || exit.ExitCode() == 5 {
				return "", errors.New("SSH 인증 또는 시스템 저널 읽기 권한을 확인하세요.")
			}
		}
		return "", errors.New("SSH 조회에 실패했습니다.")
	}
	return string(output), nil
}

func sshProbe(ctx context.Context, target sshTarget, password string) error {
	output, err := sshExecute(ctx, target, password, "timeout 15s sh -c 'command -v journalctl >/dev/null && journalctl --system --quiet --no-pager -n 1 >/dev/null && printf JOURNAL_READ_OK'")
	if err != nil {
		return err
	}
	if strings.TrimSpace(output) != "JOURNAL_READ_OK" {
		return errors.New("Invalid journal probe response")
	}
	return nil
}

func (a *accounts) serveSSH(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/nodes/"
	collect := strings.HasSuffix(r.URL.Path, "/ssh/collect")
	suffix := "/ssh/test"
	if collect {
		suffix = "/ssh/collect"
	}
	if a.roles == nil || r.Method != "POST" || !strings.HasPrefix(r.URL.Path, prefix) || !strings.HasSuffix(r.URL.Path, suffix) {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	nodeID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), suffix)
	var input struct {
		Mode     string `json:"auth_mode"`
		Password string `json:"password"`
		Hours    int    `json:"hours"`
		Lines    int    `json:"lines"`
	}
	input.Mode = "password"
	input.Hours = 24
	input.Lines = 300
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if json.NewDecoder(r.Body).Decode(&input) != nil || input.Mode != "password" && input.Mode != "controller_key" || input.Hours < 1 || input.Hours > 168 || input.Lines < 1 || input.Lines > 2000 {
		authError(w, 422, "Invalid SSH request")
		return true
	}
	if input.Mode == "controller_key" {
		input.Password = ""
	} else if input.Password == "" {
		authError(w, 400, "일회성 SSH 비밀번호를 입력하세요.")
		return true
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if input.Password != "" && r.TLS == nil && host != "localhost" && host != "127.0.0.1" && host != "::1" {
		authError(w, 400, "비밀번호 입력은 HTTPS 또는 로컬 미리보기에서만 허용됩니다.")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	var inventory, hostname string
	if err := a.roles.QueryRow(ctx, "SELECT inventory,hostname FROM nodes WHERE node_id=$1", nodeID).Scan(&inventory, &hostname); err != nil {
		authError(w, 404, "등록된 서버가 없습니다. 인벤토리를 동기화하세요.")
		return true
	}
	target, err := resolveSSH(inventory, hostname)
	action := "node-ssh-test"
	jobID := ""
	result := map[string]any{"ok": true, "node_id": nodeID, "message": "SSH 연결 및 시스템 저널 읽기 확인 완료"}
	if collect {
		action = "node-journal-collect"
	}
	if err == nil {
		if collect {
			var output string
			command := fmt.Sprintf(`timeout 30s bash -o pipefail -c 'journalctl --system --quiet --no-pager --reverse --since "%d hours ago" -n %d -o short-iso | head -c 1048576'`, input.Hours, input.Lines)
			output, err = sshExecute(ctx, target, input.Password, command)
			if err == nil && strings.TrimSpace(output) == "" {
				err = errors.New("선택한 기간에 읽을 수 있는 시스템 로그가 없습니다.")
			}
			if err == nil {
				if input.Password != "" {
					output = strings.ReplaceAll(output, input.Password, "[REDACTED]")
				}
				if len(output) > 1048576 {
					output = output[:1048576]
				}
				lines := splitLog([]byte(output))
				for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
					lines[i], lines[j] = lines[j], lines[i]
				}
				output = redactText(strings.Join(lines, "\n"))
				jobID, err = a.persistJournal(ctx, inventory, hostname, nodeID, target, input.Hours, input.Lines, output)
				if err == nil {
					result["job_id"] = jobID
					result["line_count"] = len(lines)
					result["analysis_url"] = "/rag?job_id=" + jobID
					result["message"] = "단일 서버 journald 수집 완료 (인프라 변경 없음)"
				}
			}
		} else {
			err = sshProbe(ctx, target, input.Password)
		}
	}
	input.Password = ""
	status := "completed"
	detail := map[string]string{"auth_mode": input.Mode}
	if err != nil {
		status = "failed"
		detail = map[string]string{"reason": err.Error()}
	}
	encoded, _ := json.Marshal(detail)
	auditCtx, auditCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer auditCancel()
	if _, auditErr := a.roles.Exec(auditCtx, "INSERT INTO activity_logs(username,user_token_hint,source,action,target,prompt,job_id,status,detail,transcript_path) VALUES($1,'','web',$2,$3,'',$4,$5,$6,'')", user, action, nodeID, jobID, status, string(encoded)); auditErr != nil {
		authError(w, 503, "Audit storage unavailable")
		return true
	}
	if err != nil {
		authError(w, 400, err.Error())
		return true
	}
	writeJSON(w, 200, result)
	return true
}

func (a *accounts) persistJournal(ctx context.Context, inventory, hostname, nodeID string, target sshTarget, hours, lines int, output string) (string, error) {
	token, err := randomHex(4)
	if err != nil {
		return "", err
	}
	id := "job-" + time.Now().UTC().Format("20060102150405") + "-" + token
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", id)
	input := generationInput{Title: hostname + " journald 수집", Inventory: inventory, Group: hostname, Prompt: "선택한 서버의 수집된 시스템 저널을 근거로 원인을 분석하세요.", Constraints: []string{"읽기 전용 수집", "자동 조치 금지"}, Mode: "auto"}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err = writeArtifactJSON(dir, "request.json", input); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "prompt.txt"), []byte(input.Prompt), 0600); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "server-system-logs.log"), []byte(output), 0600); err != nil {
		return "", err
	}
	if err = writeArtifactJSON(dir, "journal-collection.json", map[string]any{"node_id": nodeID, "host": target.Host, "port": target.Port, "hours": hours, "line_limit": lines, "collected_at": time.Now().UTC(), "redacted": true}); err != nil {
		return "", err
	}
	_, err = a.roles.Exec(ctx, `INSERT INTO jobs(job_id,title,prompt,inventory,group_name,constraints,status,summary,generated_yaml,validation_summary,dryrun_summary,run_summary)
 VALUES($1,$2,$3,$4,$5,$6,'SUCCESS','단일 서버 journald 수집 완료 (인프라 변경 없음)','','','','')`, id, input.Title, input.Prompt, input.Inventory, input.Group, strings.Join(input.Constraints, "\n"))
	return id, err
}
