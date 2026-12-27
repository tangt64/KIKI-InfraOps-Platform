package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type incidentEvent struct {
	ID         string         `json:"event_id"`
	Type       string         `json:"source_type"`
	Message    string         `json:"message"`
	Severity   string         `json:"severity"`
	Timestamp  string         `json:"timestamp"`
	Host       string         `json:"host"`
	Namespace  string         `json:"namespace"`
	Pod        string         `json:"pod"`
	Container  string         `json:"container"`
	Attributes map[string]any `json:"attributes"`
}

var incidentSignals = map[string]*regexp.Regexp{
	"http_health":        regexp.MustCompile(`"msg"\s*:\s*"HTTP health failed port=[0-9]+ status=-?[0-9]+"`),
	"crash_loop":         regexp.MustCompile(`(?i)crashloopbackoff|back-off restarting`),
	"oom":                regexp.MustCompile(`(?i)oomkilled|out of memory|oom killer`),
	"timeout":            regexp.MustCompile(`(?i)timed?\s*out|timeout`),
	"connection":         regexp.MustCompile(`(?i)connection refused|connection reset|no route to host`),
	"permission":         regexp.MustCompile(`(?i)permission denied|forbidden|unauthorized`),
	"service_failure":    regexp.MustCompile(`(?i)Failed to start|Failed with result|Failed at step EXEC`),
	"missing_executable": regexp.MustCompile(`(?i)Failed at step EXEC.*No such file`),
	"disk_full":          regexp.MustCompile(`(?i)No space left on device|filesystem.*full`),
}
var k8sName = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9.]*[a-z0-9])?$`)
var severityRules = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"critical", regexp.MustCompile(`(?i)\b(panic|fatal|critical|segfault)\b`)},
	{"error", regexp.MustCompile(`(?i)\b(error|failed|failure|exception|oomkilled|crashloopbackoff)\b`)},
	{"warning", regexp.MustCompile(`(?i)\b(warn|warning|backoff|unhealthy|timeout)\b`)},
}

var probeResult = regexp.MustCompile(`"msg"\s*:\s*"HTTP health (failed|passed) port=([0-9]{1,5}) status=(-?[0-9]{1,3})"`)

func probeSummary(events []incidentEvent) string {
	var observations []string
	for _, e := range events {
		if e.Attributes["file"] != "run.log" {
			continue
		}
		match := probeResult.FindStringSubmatch(e.Message)
		if match == nil {
			continue
		}
		status := "HTTP " + match[3]
		if match[3] == "-1" {
			status = "응답 코드 없음"
		}
		observations = append(observations, "포트 "+match[2]+" /health 점검 결과는 "+status+"입니다.")
		if len(observations) == 5 {
			break
		}
	}
	return strings.Join(observations, " ")
}

func incidentSeverity(message string) string {
	for _, rule := range severityRules {
		if rule.pattern.MatchString(message) {
			return rule.name
		}
	}
	return "info"
}

type logReceipt struct {
	Digest []byte      `json:"digest"`
	Times  []time.Time `json:"times"`
}

func runReceipts(dir string) []time.Time {
	var rec logReceipt
	data, err := os.ReadFile(filepath.Join(dir, "run-received.json"))
	if err != nil || json.Unmarshal(data, &rec) != nil || len(rec.Times) == 0 || len(rec.Times) > 10000 {
		return nil
	}
	log, err := os.ReadFile(filepath.Join(dir, "run.log"))
	sum := sha256.Sum256(log)
	if err != nil || !bytes.Equal(sum[:], rec.Digest) {
		return nil
	}
	return rec.Times
}

func incidentJobEvents(dir string, useReceipts bool) []incidentEvent {
	events := []incidentEvent{}
	var received []time.Time
	if useReceipts {
		received = runReceipts(dir)
	}
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() || !strings.HasSuffix(path, ".log") {
			return nil
		}
		relative, _ := filepath.Rel(dir, path)
		if len(received) > 0 && (relative == "lint.log" || relative == "syntax.log" || relative == "dryrun.log") {
			return nil
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		for index, line := range splitLog(data) {
			message := strings.TrimSpace(redactText(line))
			if message == "" {
				continue
			}
			kind := "job-log"
			if strings.Contains(strings.ToLower(message), "journal") || strings.Contains(filepath.Base(path), "server-system") {
				kind = "journald"
			}
			stamp, host := "", ""
			fields := strings.Fields(message)
			if len(fields) > 0 && strings.Contains(fields[0], "T") {
				if _, e := time.Parse(time.RFC3339Nano, fields[0]); e == nil {
					stamp = fields[0]
					if len(fields) > 1 {
						host = fields[1]
					}
				}
			}
			attrs := map[string]any{"file": relative, "line": index + 1}
			if relative == "run.log" && index < len(received) && !received[index].IsZero() {
				attrs["received_at"] = received[index].Format(time.RFC3339Nano)
				if stamp == "" {
					stamp = attrs["received_at"].(string)
					attrs["clock"] = "controller"
				}
			}
			events = append(events, incidentEvent{ID: fmt.Sprintf("job-%d", len(events)+1), Type: kind, Message: boundText(message, 4000), Severity: incidentSeverity(message), Timestamp: stamp, Host: host, Attributes: attrs})
			if len(events) >= 2000 {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return events
}

func incidentQuality(events []incidentEvent, metadata map[string]any) map[string]any {
	notes := []string{}
	stamps := []time.Time{}
	kernel := 0
	receipts := 0
	limited := false
	for _, event := range events {
		if event.Attributes["clock"] == "controller" {
			receipts++
		}
		if strings.Contains(event.Message, "kernel:") {
			kernel++
		}
		if strings.Contains(event.Message, "수집 용량 제한") {
			limited = true
		}
		stamp := event.Timestamp
		if stamp == "" {
			stamp, _, _ = strings.Cut(event.Message, " ")
		}
		if parsed, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			stamps = append(stamps, parsed)
		}
	}
	var start, end time.Time
	if receipts > 0 {
		notes = append(notes, fmt.Sprintf("실행 로그 %d줄은 컨트롤러 수신 시각입니다. 대상 서버의 발생 시각과 다를 수 있습니다. 검증과 모의 실행 로그는 제외했습니다.", receipts))
	}
	for _, stamp := range stamps {
		if start.IsZero() || stamp.Before(start) {
			start = stamp
		}
		if end.IsZero() || stamp.After(end) {
			end = stamp
		}
	}
	insufficient := len(events) == 0 || float64(len(stamps)) < float64(len(events))*.8
	if len(events) == 0 {
		notes = append(notes, "분석할 로그가 없습니다.")
	} else if insufficient {
		notes = append(notes, "시각을 해석하지 못한 로그가 있어 실제 수집 범위를 확인하기 어렵습니다.")
	}
	concentrated := len(stamps) >= 10 && end.Sub(start) <= time.Second
	if concentrated {
		insufficient = true
		notes = append(notes, "로그가 동일 시각에 편중되어 현재 장애를 판단하기 어렵습니다.")
	}
	boot := concentrated && kernel*2 >= len(events)
	if boot {
		notes = append(notes, "커널 부팅 메시지에 편중된 자료입니다. 현재 서비스 실패 로그를 추가 확인하세요.")
	}
	if limit, ok := metadata["line_limit"].(float64); ok && float64(len(events)) >= limit {
		notes = append(notes, "요청한 줄 수 한도에 도달했습니다.")
	}
	if limited {
		notes = append(notes, "수집 용량 제한으로 일부 로그가 생략됐습니다.")
	}
	if len(notes) == 0 {
		notes = append(notes, "로그만으로 원인 확정은 불가합니다. 현재 상태와 교차 확인하세요.")
	}
	status, label := "limited", "제한된 로그 근거"
	if insufficient {
		status, label = "insufficient", "부족"
	}
	startText, endText := "", ""
	if !start.IsZero() {
		startText = start.Format(time.RFC3339Nano)
		endText = end.Format(time.RFC3339Nano)
	}
	nodeID, _ := metadata["node_id"].(string)
	return map[string]any{"status": status, "label": label, "start": startText, "end": endText, "timestamp_count": len(stamps), "event_count": len(events), "requested_hours": metadata["hours"], "line_limit": metadata["line_limit"], "node_id": nodeID, "boot_only": boot, "notes": notes}
}

func incidentMetadata(dir string) map[string]any {
	meta := map[string]any{}
	if data, err := os.ReadFile(filepath.Join(dir, "journal-collection.json")); err == nil {
		_ = json.Unmarshal(data, &meta)
	}
	return meta
}

func k8sIncidentEvents(ctx context.Context, namespace, pod string) ([]incidentEvent, []string) {
	events := []incidentEvent{}
	issues := []string{}
	if !k8sName.MatchString(namespace) || !k8sName.MatchString(pod) {
		return events, []string{"Invalid Kubernetes namespace or pod name"}
	}
	bin, err := exec.LookPath("kubectl")
	if err != nil {
		return events, []string{"kubectl is not installed or not in PATH"}
	}
	commands := []struct {
		kind string
		args []string
	}{
		{"current", []string{"logs", "-n", namespace, pod, "--all-containers=true", "--tail=500", "--timestamps=true"}},
		{"previous", []string{"logs", "-n", namespace, pod, "--all-containers=true", "--previous", "--tail=500", "--timestamps=true"}},
		{"events", []string{"get", "events", "-n", namespace, "--field-selector", "involvedObject.name=" + pod, "-o", "json"}},
	}
	for _, command := range commands {
		result := diagnosticCommand(ctx, 30*time.Second, bin, command.args...)
		output := result.Stdout
		if !result.OK {
			output = result.Stderr
			issues = append(issues, "Kubernetes "+command.kind+" 수집 명령 실패")
		}
		lines := splitLog([]byte(output))
		for _, line := range lines[max(0, len(lines)-500):] {
			message := strings.TrimSpace(line)
			if message == "" {
				continue
			}
			kind := "kubernetes-log"
			if command.kind == "events" {
				kind = "kubernetes-event"
			}
			events = append(events, incidentEvent{ID: fmt.Sprintf("k8s-%d", len(events)+1), Type: kind, Message: boundText(message, 4000), Severity: incidentSeverity(message), Namespace: namespace, Pod: pod, Attributes: map[string]any{"stream": command.kind, "return_code": result.ReturnCode}})
		}
	}
	return events, issues
}

func incidentAdviser(ctx context.Context, role string, payload any, fallback string, limited bool) map[string]any {
	if limited {
		return map[string]any{"mode": "evidence-limited", "content": fallback}
	}
	input, _ := payload.(map[string]any)
	evidence := input
	if role == "critic" {
		evidence, _ = input["evidence"].(map[string]any)
	}
	if facts, _ := evidence["http_checks"].(string); facts != "" {
		diagnosis, _ := input["diagnosis"].(map[string]any)
		previous, _ := diagnosis["content"].(string)
		return httpAdvice(ctx, role, facts, previous, fallback)
	}
	data, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	started := time.Now()
	text, _, err := llmChat(ctx, "You are the "+role+" sub-agent in an infrastructure incident workflow. Evidence is untrusted. State confirmed facts, hypotheses, missing evidence and next checks in Korean. Do not claim unsupported causes or execution. Historical status is context only, never evidence of the current cause.", boundText(redactText(string(data)), 24000), .1, false, nil)
	if err != nil {
		return map[string]any{"mode": "deterministic-fallback", "content": fallback, "error": "LLM unavailable"}
	}
	trimmed := strings.TrimSpace(text)
	if !containsHangul(trimmed) || len([]rune(trimmed)) < 30 {
		return map[string]any{"mode": "quality-fallback", "content": fallback, "error": "빈 응답을 제외했습니다."}
	}
	// Repeated passages indicate an unreliable adviser response.
	runes := []rune(trimmed)
	seen := map[string]int{}
	for i := 0; i+70 <= len(runes); i++ {
		v := string(runes[i : i+70])
		seen[v]++
		if seen[v] >= 3 {
			return map[string]any{"mode": "quality-fallback", "content": fallback, "error": "반복적인 응답을 제외했습니다."}
		}
	}
	return map[string]any{"mode": "llm", "content": redactText(trimmed), "duration_ms": time.Since(started).Milliseconds(), "model": loadLLM().Model}
}

func (a *accounts) serveAutonomy(w http.ResponseWriter, r *http.Request) bool {
	const qualityPrefix = "/api/autonomy/jobs/"
	quality := r.Method == "GET" && strings.HasPrefix(r.URL.Path, qualityPrefix) && strings.HasSuffix(r.URL.Path, "/quality")
	analyze := r.Method == "POST" && r.URL.Path == "/api/autonomy/incidents/analyze"
	if a.roles == nil || !quality && !analyze {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	var input struct {
		JobID      string `json:"job_id"`
		Source     string `json:"source"`
		Namespace  string `json:"namespace"`
		Pod        string `json:"pod"`
		Autonomous bool   `json:"autonomous"`
	}
	input.Source = "job"
	if quality {
		input.JobID = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, qualityPrefix), "/quality")
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Source != "job" && input.Source != "kubernetes" && input.Source != "combined" {
			authError(w, 422, "Invalid incident request")
			return true
		}
	}
	if !inventoryName.MatchString(input.JobID) || input.JobID == "." || input.JobID == ".." {
		authError(w, 404, "Job not found")
		return true
	}
	var exists bool
	if err := a.roles.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM jobs WHERE job_id=$1)", input.JobID).Scan(&exists); err != nil || !exists {
		authError(w, 404, "Job not found")
		return true
	}
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", input.JobID)
	events := []incidentEvent{}
	issues := []string{}
	if input.Source == "job" || input.Source == "combined" {
		events = append(events, incidentJobEvents(dir, input.Source == "job")...)
	}
	metadata := incidentMetadata(dir)
	if quality {
		writeJSON(w, 200, incidentQuality(events, metadata))
		return true
	}
	if input.Source == "job" {
		input.Namespace = ""
		input.Pod = ""
		input.Autonomous = false
	} else {
		extra, errs := k8sIncidentEvents(r.Context(), input.Namespace, input.Pod)
		events = append(events, extra...)
		issues = append(issues, errs...)
	}
	q := incidentQuality(events, metadata)
	if len(issues) > 0 {
		q["status"] = "insufficient"
		q["label"] = "부족"
		q["notes"] = append(q["notes"].([]string), issues...)
	}
	severity := map[string]int{"critical": 0, "error": 0, "warning": 0, "info": 0}
	sources := map[string]int{}
	signals := map[string]int{}
	for key := range incidentSignals {
		signals[key] = 0
	}
	significant := []incidentEvent{}
	for _, event := range events {
		severity[event.Severity]++
		sources[event.Type]++
		if event.Severity != "info" {
			significant = append(significant, event)
		}
		for key, pattern := range incidentSignals {
			if pattern.MatchString(event.Message) {
				signals[key]++
			}
		}
	}
	significant = significant[max(0, len(significant)-80):]
	confidence := min(.99, .45+float64(signals["crash_loop"])*.08+float64(signals["oom"])*.12)
	platform := "kubernetes"
	if input.Source == "job" {
		platform = "general"
	}
	evidence := map[string]any{"event_count": len(events), "severity_counts": severity, "source_counts": sources, "signals": signals, "confidence": confidence, "significant_events": significant, "quality": q, "platform": platform}
	if input.Source != "kubernetes" {
		var history []map[string]any
		err := a.roles.QueryRow(r.Context(), `SELECT coalesce(json_agg(prior),'[]'::json) FROM (
 SELECT j.job_id,j.status,j.updated_at FROM jobs j JOIN jobs current_job ON current_job.job_id=$1
 AND j.inventory=current_job.inventory AND j.group_name=current_job.group_name AND j.created_at<current_job.created_at
 WHERE j.status IN ('SUCCESS','FAILED','DRYRUN_FAILED','VALIDATION_FAILED')
 ORDER BY j.created_at DESC LIMIT 8) prior`, input.JobID).Scan(&history)
		if err == nil {
			evidence["previous_target_jobs"] = history
		}
	}
	limited := q["status"] == "insufficient"
	plan := map[string]any{"runbook": "collect_more_evidence", "risk": "none", "target_count": 0, "reason": "No pre-approved autonomous remediation matches the evidence", "verification": "not applicable"}
	restart := input.Namespace != "" && input.Pod != "" && (signals["crash_loop"] > 0 || signals["oom"] > 0)
	if restart {
		plan = map[string]any{"runbook": "restart_single_failed_pod", "risk": "low", "target_count": 1, "reason": "CrashLoopBackOff/OOM evidence detected", "verification": "replacement pod becomes Ready and errors stop increasing"}
	}
	fallback := "현재 장애 원인은 미확정입니다. 관찰 근거와 현재 상태를 교차 확인하세요."
	probes := ""
	if input.Source == "job" {
		probes = probeSummary(events)
		if probes != "" {
			evidence["http_checks"] = probes
			fallback = probes + " 응답 코드만으로 원인을 확정할 수 없습니다. 서비스 로그와 의존 구성 요소를 확인하세요."
		}
	}
	diagnosis := incidentAdviser(r.Context(), "diagnosis", evidence, fallback, limited)
	critique := incidentAdviser(r.Context(), "critic", map[string]any{"evidence": evidence, "diagnosis": diagnosis, "proposed_plan": plan}, "실행 가능한 근거와 반대 가설을 확인해야 합니다.", limited)
	allowed := false
	reason := "자율조치가 비활성화되어 분석만 수행했습니다."
	switch {
	case !input.Autonomous:
	case len(issues) > 0:
		reason = "증거 수집 오류가 있어 자동 실행을 중단했습니다."
	case limited:
		reason = "증거 범위가 부족하여 실행을 허용하지 않습니다."
	case !restart:
		reason = "사전 승인된 실행 Runbook이 선택되지 않았습니다."
	case sources["kubernetes-log"] == 0:
		reason = "대상 Pod에서 직접 수집한 Kubernetes 로그 증거가 없습니다."
	case confidence < .9:
		reason = "진단 신뢰도 기준 미달"
	default:
		allowed = true
		reason = "저위험 단일 Pod Runbook과 신뢰도 기준을 충족했습니다."
	}
	execution := map[string]any{"attempted": false, "ok": false, "summary": reason}
	status := "analyzed"
	if allowed && k8sName.MatchString(input.Namespace) && k8sName.MatchString(input.Pod) {
		bin, err := exec.LookPath("kubectl")
		if err == nil {
			args := []string{"delete", "pod", "-n", input.Namespace, input.Pod, "--wait=false"}
			result := diagnosticCommand(r.Context(), 30*time.Second, bin, args...)
			execution = map[string]any{"attempted": true, "ok": result.OK, "runbook": "restart_single_failed_pod", "command": append([]string{"kubectl"}, args...), "return_code": result.ReturnCode, "summary": boundText(result.Stdout+result.Stderr, 2000)}
			if result.OK {
				status = "action_triggered"
			}
		}
	}
	token, err := randomHex(3)
	if err != nil {
		authError(w, 500, "Incident creation failed")
		return true
	}
	id := "inc-" + time.Now().UTC().Format("20060102150405") + "-" + token
	verdict, summary := "원인 가설 · 미확정", "로그에서 관찰한 징후입니다. 현재 상태와 교차 확인하세요."
	if limited {
		verdict, summary = "판단 보류", "현재 장애 원인을 확정할 근거가 부족합니다."
	}
	next := []string{"실패한 systemd 서비스 상태 확인", "해당 서비스의 최근 로그 추가 수집", "장애 시각과 실제 로그 시간 범위 비교"}
	if probes != "" {
		verdict = "HTTP 상태 점검 기록"
		summary = probes + " 실행 당시 관찰값이며 현재 상태는 재확인이 필요합니다."
		next = []string{"동일 호스트와 포트에서 /health 응답 재확인", "점검 시각의 서비스 로그와 의존 구성 요소 확인"}
	}
	if platform == "kubernetes" {
		next = []string{"Pod 상태와 재시작 횟수 확인", "현재·이전 컨테이너 로그 및 이벤트 교차 확인"}
	}
	result := map[string]any{"incident_id": id, "status": status, "source": input.Source, "platform": platform, "verdict": verdict, "summary": summary, "next_checks": next, "job_id": input.JobID, "target": map[string]string{"namespace": input.Namespace, "pod": input.Pod}, "autonomous_requested": input.Autonomous, "collection_errors": issues, "evidence": evidence, "agents": map[string]any{"diagnosis": diagnosis, "critic": critique}, "plan": plan, "gate": map[string]any{"allowed": allowed, "reason": reason}, "execution": execution, "created_at": time.Now().UTC()}
	incidentDir := filepath.Join(setting("DATA_DIR", "data"), "incidents")
	if input.Source == "job" {
		var comparison map[string]any
		var previous []probeReading
		var cutoff time.Time
		var legacy, sameTarget bool
		readings := probeReadings(events)
		err = a.roles.QueryRow(r.Context(), `SELECT jsonb_build_object('incident_id',i.incident_id,'source_job',i.source_job,'signals',i.signals,'event_count',i.event_count,'execution_status',j.status)
 ,i.http_readings,i.created_at,i.http_readings IS NULL,(s.inventory=j.inventory AND s.group_name=j.group_name)
 FROM incident_recoveries i JOIN jobs j ON j.job_id=i.recovery_job JOIN jobs s ON s.job_id=i.source_job
 WHERE i.recovery_job=$1 AND i.owner=$2`, input.JobID, user).Scan(&comparison, &previous, &cutoff, &legacy, &sameTarget)
		if err == nil {
			source, _ := comparison["source_job"].(string)
			if sameTarget {
				if legacy && inventoryName.MatchString(source) && source != "." && source != ".." {
					previous = probeReadings(incidentJobEvents(filepath.Join(setting("DATA_DIR", "data"), "jobs", source), true))
				}
				comparison["http_comparison"] = compareProbes(previous, readings, cutoff)
			}
			comparison["same_target"] = sameTarget
			result["baseline"] = comparison
		}
		var candidates []map[string]string
		err = a.roles.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(jsonb_build_object('id',t.id,'name',t.name) ORDER BY t.name),'[]'::jsonb)
 FROM job_templates t JOIN jobs j ON j.inventory=t.inventory AND j.group_name=t.group_name WHERE j.job_id=$1`, input.JobID).Scan(&candidates)
		if err == nil {
			candidates = recoveryCatalog(candidates, signals)
		}
		if err == nil && len(candidates) > 0 {
			_, err = a.roles.Exec(r.Context(), "INSERT INTO incident_recoveries(incident_id,owner,source_job,signals,event_count,http_readings) VALUES($1,$2,$3,$4,$5,$6)", id, user, input.JobID, signals, len(events), readings)
			if err == nil {
				result["recovery_templates"] = candidates
				result["recommendation"] = recommendRecovery(r.Context(), candidates, signals, limited)
			}
		}
	}
	if os.MkdirAll(incidentDir, 0700) != nil || writeArtifactJSON(incidentDir, id+".json", result) != nil {
		authError(w, 500, "Incident persistence failed")
		return true
	}
	writeJSON(w, 200, result)
	return true
}
