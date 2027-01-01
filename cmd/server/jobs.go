package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"kiki-ops/internal/dispatch"
	"kiki-ops/internal/vault"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type jobRecord struct {
	ID          string    `json:"job_id"`
	Title       string    `json:"title"`
	Inventory   string    `json:"inventory"`
	Group       string    `json:"group_name"`
	Prompt      string    `json:"prompt"`
	Constraints []string  `json:"constraints"`
	Status      string    `json:"status"`
	Summary     string    `json:"summary"`
	YAML        string    `json:"generated_yaml"`
	Validation  string    `json:"validation_summary"`
	Dryrun      string    `json:"dryrun_summary"`
	Run         string    `json:"run_summary"`
	Created     time.Time `json:"created_at"`
	Updated     time.Time `json:"updated_at"`
}

const jobColumns = "job_id,title,inventory,group_name,prompt,COALESCE(constraints,''),status,COALESCE(summary,''),COALESCE(generated_yaml,''),COALESCE(validation_summary,''),COALESCE(dryrun_summary,''),COALESCE(run_summary,''),created_at,updated_at"

func scanJob(row pgx.Row) (jobRecord, error) {
	var j jobRecord
	var constraints string
	err := row.Scan(&j.ID, &j.Title, &j.Inventory, &j.Group, &j.Prompt, &constraints, &j.Status, &j.Summary, &j.YAML, &j.Validation, &j.Dryrun, &j.Run, &j.Created, &j.Updated)
	j.Constraints = []string{}
	for _, line := range strings.Split(strings.ReplaceAll(constraints, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			j.Constraints = append(j.Constraints, line)
		}
	}
	return j, err
}

func ansibleWSL() bool {
	mode := strings.ToLower(setting("ANSIBLE_EXECUTION_MODE", "auto"))
	if mode == "wsl" {
		return true
	}
	if mode == "native" || runtime.GOOS != "windows" {
		return false
	}
	_, err := exec.LookPath(setting("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook"))
	_, wslErr := exec.LookPath("wsl.exe")
	return err != nil && wslErr == nil
}

func ansiblePath(ctx context.Context, path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil || !ansibleWSL() || runtime.GOOS != "windows" {
		return path, err
	}
	out, err := exec.CommandContext(ctx, "wsl.exe", "-d", setting("ANSIBLE_WSL_DISTRO", "Rocky-9"), "--", "wslpath", "-a", path).Output()
	return strings.TrimSpace(string(out)), err
}

func ansibleCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	if ansibleWSL() {
		args = append([]string{"-d", setting("ANSIBLE_WSL_DISTRO", "Rocky-9"), "--", bin}, args...)
		bin = "wsl.exe"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = dispatch.ToolEnv()
	return cmd
}

func jobExecutionPaths(j jobRecord) (string, string, string, error) {
	if !inventoryName.MatchString(j.ID) || j.ID == "." || j.ID == ".." || !inventoryName.MatchString(j.Inventory) || j.Inventory == "." || j.Inventory == ".." {
		return "", "", "", errors.New("Invalid job path")
	}
	inventory, err := inventoryPath(j.Inventory)
	if err != nil {
		return "", "", "", err
	}
	if _, err = os.Stat(inventory); err != nil {
		return "", "", "", err
	}
	dir, err := filepath.Abs(filepath.Join(setting("DATA_DIR", "data"), "jobs", j.ID))
	if err != nil {
		return "", "", "", err
	}
	playbook := filepath.Join(dir, "site.yml")
	if _, err = os.Stat(playbook); os.IsNotExist(err) {
		playbook = filepath.Join(dir, "playbook.yml")
	}
	if _, err = os.Stat(playbook); err != nil {
		return "", "", "", err
	}
	return inventory, playbook, dir, nil
}

func (a *accounts) serveJobs(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/jobs"
	if a.roles == nil || r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/")
	list := r.Method == "GET" && r.URL.Path == prefix
	detail := r.Method == "GET" && r.URL.Path != prefix && len(parts) == 1
	stream := r.Method == "POST" && len(parts) == 3 && parts[2] == "stream" && (parts[1] == "dryrun" || parts[1] == "run")
	action := r.Method == "POST" && (stream || len(parts) == 2 && (parts[1] == "approve" || parts[1] == "dryrun" || parts[1] == "run" || parts[1] == "validate"))
	if !list && !detail && !action {
		return false
	}
	actor, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	ctx := r.Context()
	if list {
		rows, err := a.roles.Query(ctx, "SELECT "+jobColumns+" FROM jobs ORDER BY created_at DESC")
		if err != nil {
			authError(w, 503, "Job storage unavailable")
			return true
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			j, e := scanJob(rows)
			if e != nil {
				authError(w, 503, "Job storage unavailable")
				return true
			}
			items = append(items, map[string]any{"job_id": j.ID, "title": j.Title, "inventory": j.Inventory, "group_name": j.Group, "status": j.Status, "created_at": j.Created})
		}
		if rows.Err() != nil {
			authError(w, 503, "Job storage unavailable")
			return true
		}
		writeJSON(w, 200, items)
		return true
	}
	j, err := scanJob(a.roles.QueryRow(ctx, "SELECT "+jobColumns+" FROM jobs WHERE job_id=$1", parts[0]))
	if errors.Is(err, pgx.ErrNoRows) {
		authError(w, 404, "Job not found")
		return true
	}
	if err != nil {
		authError(w, 503, "Job storage unavailable")
		return true
	}
	if detail {
		writeJSON(w, 200, j)
		return true
	}
	operation := parts[1]
	if !a.inventoryAccess(w, r, actor, j.Inventory, operation) {
		return true
	}
	if operation == "validate" {
		a.validateJob(w, r, j)
		return true
	}
	expected := map[string]string{"approve": "DRYRUN_OK", "dryrun": "VALIDATED", "run": "APPROVED"}[operation]
	resume := j.Status == "RESULT_UNKNOWN" && (operation == "dryrun" || operation == "run")
	if j.Status != expected && !resume {
		authError(w, 400, "Job requires status "+expected)
		return true
	}
	if operation == "approve" {
		a.voteJob(w, r, j, actor)
		return true
	}
	return a.executeJob(w, r, j, actor, operation, stream, resume, 0)
}

func (a *accounts) executeJob(w http.ResponseWriter, r *http.Request, j jobRecord, actor, operation string, stream, resume bool, restoreID int64) bool {
	ctx := r.Context()
	expected := map[string]string{"dryrun": "VALIDATED", "run": "APPROVED"}[operation]
	inventory, playbook, dir, err := jobExecutionPaths(j)
	if err != nil {
		authError(w, 400, "Inventory or playbook unavailable")
		return true
	}
	inventory, err = ansiblePath(ctx, inventory)
	if err != nil {
		authError(w, 400, "Inventory path unavailable")
		return true
	}
	playbook, err = ansiblePath(ctx, playbook)
	if err != nil {
		authError(w, 400, "Playbook path unavailable")
		return true
	}
	route, err := routeFor(j)
	if err != nil {
		authError(w, 503, err.Error())
		return true
	}
	vaultFile, vaultErr := vault.Resolve(j.Inventory)
	if vaultErr != nil || (vaultFile != "" && ansibleWSL()) {
		authError(w, 503, "러너의 Vault 설정과 파일 권한을 확인하세요.")
		return true
	}
	if restoreID != 0 && !route.Recover {
		return false
	}
	if route.Recover {
		release, err := a.lockExecution(ctx, j.ID)
		if err != nil {
			authError(w, 409, "Execution already supervised or lock unavailable")
			return true
		}
		defer release()
		route.actor = actor
		if restoreID != 0 {
			var current bool
			err = a.roles.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runner_queue q JOIN jobs j ON j.job_id=q.job_id
   WHERE q.id=$1 AND q.job_id=$2 AND q.recovery_route=$3 AND j.status=$4 AND j.updated_at=$5 AND q.operation=$6 AND q.state=$7)`,
				restoreID, j.ID, routeSignature(route), j.Status, j.Updated, operation, map[bool]string{true: "RUNNING", false: "QUEUED"}[resume]).Scan(&current)
			if err != nil || !current {
				return false
			}
		}
	}
	var queueID int64
	var runner string
	if resume {
		// Reuse the original queue lease and peer. Never claim a new execution.
		if !route.Recover || a.roles.QueryRow(ctx, "SELECT id,peer FROM runner_queue WHERE job_id=$1 AND operation=$2 AND state='RUNNING' AND remote_pool=$3", j.ID, operation, route.Pool).Scan(&queueID, &runner) != nil || route.Peers[runner] == "" {
			authError(w, 409, "Original runner required")
			return true
		}
		tag, e := a.roles.Exec(ctx, "UPDATE jobs SET status='RUNNING',updated_at=now() WHERE job_id=$1 AND status=$3 AND updated_at=$2", j.ID, j.Updated, j.Status)
		if e != nil || tag.RowsAffected() != 1 {
			authError(w, 409, "Recovery already active")
			return true
		}
	} else {
		queueID = restoreID
		if queueID == 0 {
			queueID, err = a.queueJob(ctx, j, operation, expected, route)
		}
		if err != nil {
			if operation == "run" && requireSecondApproval(j.Inventory) {
				authError(w, 409, "실행을 보류했습니다. 현재 버전의 이중 승인 여부와 대기열 상태를 확인하세요.")
				return true
			}
			authError(w, 409, "Job state changed or queue unavailable")
			return true
		}
		queueCtx, queueCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer queueCancel()
		runner, err = a.claimRunner(queueCtx, queueID, j.ID, route)
		if err != nil {
			a.finishRunner(queueID, "FAILED")
			_, _ = a.roles.Exec(context.Background(), "UPDATE jobs SET status=$2 WHERE job_id=$1 AND status='QUEUED'", j.ID, expected)
			if errors.Is(err, errApprovalRevoked) {
				_, _ = a.roles.Exec(context.Background(), "INSERT INTO activity_logs(username,action,target,job_id,status) VALUES($1,'job.approval_check',$2,$3,'denied')", actor, j.Inventory, j.ID)
				authError(w, 409, "대기 중 승인 권한이 변경됐습니다. 다시 검증하고 승인하세요.")
				return true
			}
			authError(w, 503, "Runner unavailable")
			return true
		}
	}
	queueState := "FAILED"
	tracked := route.Pool != "" && route.Recover
	var session dispatch.Session
	if tracked {
		session.ID = executionID(j, queueID, runner, operation)
		queueState = "RESULT_UNKNOWN"
	}
	defer func() {
		if queueState == "RESULT_UNKNOWN" {
			c, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_, _ = a.roles.Exec(c, "UPDATE jobs SET status='RESULT_UNKNOWN',updated_at=now() WHERE job_id=$1 AND status='RUNNING'", j.ID)
			return
		}
		a.finishRunner(queueID, queueState)
	}()

	timeout, err := strconv.Atoi(setting("ANSIBLE_COMMAND_TIMEOUT", "600"))
	if err != nil || timeout < 1 {
		timeout = 600
	}
	window := time.Duration(timeout) * time.Second
	if tracked {
		window += 45 * time.Second
	}
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), window)
	defer cancel()
	args := []string{"-i", inventory, playbook}
	if operation == "dryrun" {
		args = append(args, "--check")
		if vaultFile == "" {
			args = append(args, "--diff")
		}
	}
	cmd := ansibleCommand(runCtx, setting("ANSIBLE_PLAYBOOK_BIN", "ansible-playbook"), args...)
	if route.Pool != "" {
		if resume {
			timeout = 0
		}
		cmd, err = sessionCommand(runCtx, route.Peers[runner], j, operation, timeout, &session)
		if err != nil {
			if !resume {
				queueState = "FAILED"
				_, _ = a.roles.Exec(runCtx, "UPDATE jobs SET status=$2 WHERE job_id=$1 AND status='RUNNING'", j.ID, expected)
			}
			authError(w, 503, "Remote runner staging failed")
			return true
		}
	} else {
		cmd.Env = append(cmd.Env, "ANSIBLE_FORCE_COLOR=0", "PYTHONUNBUFFERED=1")
	}
	if route.Pool == "" && !ansibleWSL() && vaultFile == "" {
		traceDir, cleanupTrace, traceErr := prepareLookupTrace()
		if traceErr == nil {
			defer cleanupTrace()
			pythonPath := traceDir
			if inherited := os.Getenv("PYTHONPATH"); inherited != "" {
				pythonPath += string(os.PathListSeparator) + inherited
			}
			cmd.Env = append(cmd.Env, "PYTHONPATH="+pythonPath, "KIKI_LOOKUP_TRACE=1")
		}
	}
	started := time.Now()
	safeArgs := make([]string, len(cmd.Args))
	for i, arg := range cmd.Args {
		safeArgs[i] = redactText(arg)
	}
	emit := func(event string, payload map[string]any) {}
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		emit = func(event string, payload map[string]any) {
			payload["event"] = event
			_ = json.NewEncoder(w).Encode(payload)
			if flush, ok := w.(http.Flusher); ok {
				flush.Flush()
			}
		}
		emit("execution_start", map[string]any{"job_id": j.ID, "action": operation, "message": "Starting Ansible " + operation, "inventory_path": inventory, "playbook_path": playbook, "runner": runner, "target": j.Group})
		emit("command_start", map[string]any{"command": safeArgs, "log_file": operation + ".log"})
	}
	logPath := filepath.Join(dir, operation+".log")
	var logFile *os.File
	var openErr error
	if resume {
		logFile, openErr = os.CreateTemp(dir, ".recover-*")
		if openErr == nil {
			defer os.Remove(logFile.Name())
		}
	} else {
		logFile, openErr = os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	}
	var runErr error
	resultCode, reconnects := -1, 0
	if openErr != nil {
		runErr = openErr
	} else {
		if !resume {
			_ = os.Remove(filepath.Join(dir, operation+"-received.json"))
		}
		digest := sha256.New()
		writer := &jobLogWriter{file: io.MultiWriter(logFile, digest), emit: emit}
		cmd.Stdout = writer
		cmd.Stderr = writer
		if vaultFile != "" {
			_, _ = writer.Write([]byte("Vault 적용 · 상세 출력 및 변경점 숨김\n"))
			if route.Pool == "" {
				vault.Protect(cmd, vaultFile)
			} else {
				cmd.Stdout = io.Discard
				cmd.Stderr = io.Discard
			}
		}
		if tracked {
			var dest io.Writer = writer
			if vaultFile != "" {
				dest = io.Discard
			}
			resultCode, reconnects = watchSession(runCtx, cmd, route.Peers[runner], session, dest)
			if resultCode == runnerInterrupted {
				runErr = errors.New("Runner 재부팅으로 실행 중단 · 종료 기록 없음 · 자동 재실행 차단")
			} else if resultCode == runnerUnaccepted {
				runErr = errors.New("Runner가 수락하기 전 실행 중단 · 지연된 실행 요청 차단")
			} else if resultCode < 0 {
				runErr = errors.New("원격 결과 확인 대기 중 · 동일 작업 재요청 시 결과만 조회합니다")
			} else {
				if restoreID != 0 && resume {
					_, _ = writer.Write([]byte("\n[Controller] 재시작 후 기존 실행 결과 자동 복원 (재실행 없음)\n"))
				} else if reconnects > 0 || resume {
					_, _ = writer.Write([]byte("\n[Runner] SSH 재연결 · 기존 실행 결과 복구 완료 (재실행 없음)\n"))
				}
				if resultCode != 0 {
					runErr = errors.New("remote exit status " + strconv.Itoa(resultCode))
				}
			}
		} else {
			runErr = cmd.Run()
		}
		if runErr != nil {
			_, _ = writer.Write([]byte("\n" + runErr.Error() + "\n"))
		}
		if err := writer.flush(); runErr == nil {
			runErr = err
		}
		if err := logFile.Close(); runErr == nil {
			runErr = err
		}
		if resume && resultCode != -1 {
			if err := os.Rename(logFile.Name(), logPath); err != nil {
				resultCode = -1
				runErr = err
			}
		}
		if len(writer.received) > 0 && (!resume || resultCode != -1) {
			_ = writeArtifactJSON(dir, operation+"-received.json", logReceipt{digest.Sum(nil), writer.received})
		}
	}
	status, column, label := "SUCCESS", "run_summary", "Run"
	if operation == "dryrun" {
		status, column, label = "DRYRUN_OK", "dryrun_summary", "Dry-run"
	}
	summary := label + " succeeded"
	if runErr != nil {
		summary = label + " failed"
		if operation == "dryrun" {
			status = "DRYRUN_FAILED"
		} else {
			status = "FAILED"
		}
	}
	if tracked && resultCode == 0 && runErr != nil {
		resultCode = -1
	}
	if tracked && resultCode == runnerInterrupted {
		status = "INTERRUPTED"
		summary = "Runner 재부팅 감지 · 실행 중단 · 변경 내역 확인 필요"
	} else if tracked && resultCode == runnerUnaccepted {
		status = "INTERRUPTED"
		summary = "Runner 수락 전 실행 중단 · 슬롯 반환"
	} else if tracked && resultCode < 0 {
		status = "RESULT_UNKNOWN"
		summary = "결과 미확인 · 같은 작업으로 결과만 다시 조회하세요."
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	j, err = scanJob(a.roles.QueryRow(finishCtx, "WITH finished AS (UPDATE jobs SET status=$2,"+column+`=$3,updated_at=now() WHERE job_id=$1 AND status='RUNNING' RETURNING *),
 release_slot AS (UPDATE runner_queue SET state=$2,finished_at=clock_timestamp() FROM finished WHERE runner_queue.id=$7 AND runner_queue.job_id=finished.job_id AND runner_queue.state='RUNNING' AND $2<>'RESULT_UNKNOWN'),
 audit AS (INSERT INTO activity_logs(username,action,target,job_id,status)
 SELECT $6,'job.'||$5::text,left(inventory||'/'||group_name,128),job_id,status FROM finished),
 notice AS (INSERT INTO webhook_events(destination,kind,resource,status)
 SELECT dest,$5,job_id,status FROM finished CROSS JOIN unnest($4::text[]) AS targets(dest))
 SELECT `+jobColumns+" FROM finished", j.ID, status, summary, destinations(), operation, actor, queueID))
	if err != nil {
		if stream {
			emit("error", map[string]any{"message": "Job result persistence failed"})
			return true
		}
		authError(w, 503, "Job result persistence failed")
		return true
	}
	queueState = status
	var returnCode any
	if tracked {
		if resultCode >= 0 {
			returnCode = resultCode
		}
	} else if cmd.ProcessState != nil {
		returnCode = cmd.ProcessState.ExitCode()
	}
	metadata := map[string]any{"command": safeArgs, "runner": runner, "target": j.Group, "return_code": returnCode, "duration_ms": time.Since(started).Milliseconds(), "status": status, "action": operation}
	if tracked {
		metadata["execution_id"] = session.ID
		metadata["reconnects"] = reconnects
		metadata["resume"] = resume
		metadata["controller_restored"] = restoreID != 0
	}
	_ = writeArtifactJSON(dir, operation+"-execution.json", metadata)
	if stream {
		ok := runErr == nil

		emit("command_complete", map[string]any{"ok": ok, "summary": summary, "return_code": returnCode, "duration_ms": time.Since(started).Milliseconds(), "log": ""})
		emit("job_updated", map[string]any{"job": j, "summary": summary, "ok": ok, "message": "Saved Ansible " + operation + " result"})
		emit("done", map[string]any{"ok": ok, "message": "Ansible " + operation + " complete"})
		return true
	}
	writeJSON(w, 200, j)
	return true
}

type jobLogWriter struct {
	received  []time.Time
	file      io.Writer
	emit      func(string, map[string]any)
	pending   string
	inKey     bool
	truncated bool
}

func (l *jobLogWriter) Write(data []byte) (int, error) {
	l.pending += string(data)
	for {
		index := strings.IndexByte(l.pending, '\n')
		if index < 0 {
			break
		}
		if !l.truncated {
			if err := l.line(strings.TrimRight(l.pending[:index], "\r"), "\n"); err != nil {
				return 0, err
			}
		}
		l.truncated = false
		l.pending = l.pending[index+1:]
	}
	if len(l.pending) > 1<<20 {
		if !l.truncated {
			if strings.Contains(l.pending, "-----BEGIN ") {
				l.inKey = true
			}
			if err := l.line("[oversized line omitted]", "\n"); err != nil {
				return 0, err
			}
		}
		l.truncated = true
		l.pending = ""
	}
	return len(data), nil
}

func (l *jobLogWriter) line(line, suffix string) error {
	if strings.Contains(line, "-----BEGIN ") && strings.Contains(line, "PRIVATE KEY-----") {
		l.inKey = true
	}
	if l.inKey {
		if strings.Contains(line, "-----END ") && strings.Contains(line, "PRIVATE KEY-----") {
			l.inKey = false
		}
		line = "[REDACTED PRIVATE KEY]"
	} else {
		line = redactText(line)
	}
	if _, err := io.WriteString(l.file, line+suffix); err != nil {
		return err
	}
	at := time.Now().UTC()
	if len(l.received) < 10000 {
		l.received = append(l.received, at)
	}
	l.emit("ansible_stdout", map[string]any{"line": line, "received_at": at})
	return nil
}
func (l *jobLogWriter) flush() error {
	if l.pending == "" || l.truncated {
		return nil
	}
	tail := l.pending
	l.pending = ""
	return l.line(tail, "")
}
