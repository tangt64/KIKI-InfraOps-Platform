package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const remoteMetrics = `timeout 20s python3 -c '
import json, os, subprocess
with open("/proc/meminfo") as f:
    mem = {line.split(":")[0]: int(line.split()[1]) for line in f}
disk = subprocess.run(["df","-P","-x","tmpfs","-x","devtmpfs"], capture_output=True, text=True, timeout=5)
units = subprocess.run(["systemctl","--failed","--no-legend","--plain","--no-pager"], capture_output=True, text=True, timeout=5)
if disk.returncode or units.returncode: raise SystemExit("Probe unavailable")
disks = [int(line.split()[-2].rstrip("%")) for line in disk.stdout.splitlines()[1:]]
print(json.dumps({"load":os.getloadavg()[0], "cpus":os.cpu_count(), "memory":round(100*(1-mem["MemAvailable"]/mem["MemTotal"]),1), "disk":max(disks), "failed_services":units.stdout.splitlines()[:30], "failed_count":len(units.stdout.splitlines())}))
'`

func monitorSignals(metrics map[string]any) ([]string, error) {
	values := map[string]float64{}
	for _, key := range []string{"load", "cpus", "memory", "disk", "failed_count"} {
		value, ok := metrics[key].(float64)
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return nil, errors.New("Invalid probe metrics")
		}
		values[key] = value
	}
	if values["cpus"] < 1 || values["memory"] > 100 || values["disk"] > 100 {
		return nil, errors.New("Invalid probe range")
	}
	signals := []string{}
	if values["disk"] >= 85 {
		signals = append(signals, "disk")
	}
	if values["memory"] >= 90 {
		signals = append(signals, "memory")
	}
	if values["load"]/values["cpus"] >= 2 {
		signals = append(signals, "load")
	}
	if values["failed_count"] > 0 {
		signals = append(signals, "failed_service")
	}
	return signals, nil
}

func monitorObserve(ctx context.Context, inventory, hostname, objective string, previous map[string]any, phase func(string)) map[string]any {
	result := map[string]any{"health": "unknown", "ai": "not_run", "summary": "상태 수집 실패: SSH 키·호스트 키·python3·systemd 읽기 권한을 확인하세요.", "signals": []string{}, "trace": []string{"상태 조회"}}
	target, err := resolveSSH(inventory, hostname)
	if err != nil {
		return result
	}
	probeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, err := sshExecute(probeCtx, target, "", remoteMetrics)
	var metrics map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &metrics) != nil {
		return result
	}
	signals, err := monitorSignals(metrics)
	if err != nil {
		return result
	}
	// Keep the numeric evidence only until the shared redaction and AI analysis are applied.
	delete(metrics, "failed_services")
	health := "normal"
	if len(signals) > 0 {
		health = "warning"
		result["health"] = "warning"
	}
	result["signals"] = signals
	result["metrics"] = metrics
	result["observed_health"] = health
	result["ai"] = "unavailable"
	result["summary"] = "AI 진단 불가: 수집 근거는 보존됩니다."
	evidence := map[string]any{"objective": objective, "metrics": metrics, "signals": signals, "previous": previous["metrics"]}
	phase("analyzing")
	var decision struct {
		Tool    string `json:"tool"`
		Summary string `json:"summary"`
	}
	if askMonitor(ctx, `Choose at most one follow-up tool. JSON schema: {"tool":"none|journal","summary":"reason"}`, evidence, &decision) != nil || decision.Tool != "none" && decision.Tool != "journal" || len(decision.Summary) < 5 || len(decision.Summary) > 6000 {
		return result
	}
	trace := []string{"상태 조회", "도구 선택: " + decision.Tool}
	result["trace"] = trace
	result["reason"] = redactText(decision.Summary)
	journalFailed := false
	if decision.Tool == "journal" {
		phase("collecting_logs")
		logCtx, logCancel := context.WithTimeout(ctx, 45*time.Second)
		journal, err := sshExecute(logCtx, target, "", `timeout 30s bash -o pipefail -c 'journalctl --system --quiet --no-pager --reverse --since "1 hours ago" -n 100 -o short-iso | head -c 1048576'`)
		logCancel()
		if err != nil || strings.TrimSpace(journal) == "" {
			journalFailed = true
			evidence["journal_error"] = "로그 추가 수집 실패 또는 해당 기간 로그 없음"
			trace = append(trace, "로그 추가 수집 실패 또는 해당 기간 로그 없음")
		} else {
			journal = redactText(journal)
			runes := []rune(journal)
			if len(runes) > 12000 {
				journal = string(runes[:12000])
			}
			evidence["journal"] = journal
			result["journal"] = journal
		}
	}
	phase("analyzing")
	var diagnosis struct {
		Verdict string   `json:"verdict"`
		Summary string   `json:"summary"`
		Next    []string `json:"next_checks"`
	}
	if askMonitor(ctx, `Assess current observations; one sample does not prove recovery. Missing evidence requires unknown. Preserve rule warnings. JSON schema: {"verdict":"normal|warning|unknown","summary":"diagnosis","next_checks":["read-only suggestion"]}`, evidence, &diagnosis) != nil || diagnosis.Verdict != "normal" && diagnosis.Verdict != "warning" && diagnosis.Verdict != "unknown" || len(diagnosis.Summary) < 5 || len(diagnosis.Summary) > 9000 || len(diagnosis.Next) > 5 {
		return result
	}
	if len(signals) > 0 {
		diagnosis.Verdict = "warning"
	} else if journalFailed && diagnosis.Verdict == "normal" {
		diagnosis.Verdict = "unknown"
	}
	for i, value := range diagnosis.Next {
		diagnosis.Next[i] = redactText(value)
	}
	result["health"] = diagnosis.Verdict
	result["ai"] = "completed"
	result["summary"] = redactText(diagnosis.Summary)
	result["next_checks"] = diagnosis.Next
	result["trace"] = append(trace, "SLM 진단 완료 · 변경 조치 없음")
	return result
}

func monitorTick(ctx context.Context, pool *pgxpool.Pool) error {
	now := epochNow()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO worker_heartbeats(worker_name,status,detail,last_seen_at)
 VALUES('monitor-agent','running','{}',now()) ON CONFLICT(worker_name) DO UPDATE SET status='running',last_seen_at=now(),updated_at=now()`); err != nil {
		return err
	}
	var id, actor, objective string
	var previous map[string]any
	err = tx.QueryRow(ctx, `SELECT node_id,actor,latest,objective FROM monitor_targets
 WHERE lease_until<$1 AND (requested OR (enabled AND next_due<=$1))
 ORDER BY next_due LIMIT 1 FOR UPDATE SKIP LOCKED`, now).Scan(&id, &actor, &previous, &objective)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	token, err := randomHex(16)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE monitor_targets SET lease_until=$2,token=$3,phase='observing',requested=false WHERE node_id=$1", id, now+300, token); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE monitor_runs SET finished=$2,result='{"health":"unknown","summary":"워커 실행 중단 또는 임대 만료"}' WHERE node_id=$1 AND finished=0`, id, now); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO monitor_runs(id,node_id,started,finished,actor,result) VALUES($1,$2,$3,0,$4,'{}')", token, id, now, actor); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	var inventory, hostname string
	err = pool.QueryRow(ctx, "SELECT inventory,hostname FROM nodes WHERE node_id=$1", id).Scan(&inventory, &hostname)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	missing := errors.Is(err, pgx.ErrNoRows)
	result := monitorObserve(ctx, inventory, hostname, objective, previous, func(phase string) {
		_, _ = pool.Exec(ctx, "UPDATE monitor_targets SET phase=$3 WHERE node_id=$1 AND token=$2", id, token, phase)
	})
	finished := epochNow()
	signals, _ := result["signals"].([]string)
	signature := strings.Join(signals, ",")
	if signature == "" {
		signature, _ = result["health"].(string)
	}
	result["signature"] = signature
	result["event_id"] = token
	result["occurrences"] = 1
	result["transition"] = "상태 변화"
	if previous["signature"] == signature {
		if event, ok := previous["event_id"].(string); ok {
			result["event_id"] = event
		}
		if count, ok := previous["occurrences"].(float64); ok {
			result["occurrences"] = count + 1
		}
		result["transition"] = "유지"
	}
	result["collected_at"] = finished
	completeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	done, err := pool.Begin(completeCtx)
	if err != nil {
		return err
	}
	defer done.Rollback(completeCtx)
	changed, err := done.Exec(completeCtx, "UPDATE monitor_targets SET latest=$3,phase='idle',lease_until=0,next_due=$4+interval,enabled=CASE WHEN $5 THEN false ELSE enabled END WHERE node_id=$1 AND token=$2", id, token, result, finished, missing)
	if err != nil {
		return err
	}
	if changed.RowsAffected() != 1 {
		return nil
	}
	if _, err = done.Exec(completeCtx, "UPDATE monitor_runs SET finished=$2,result=$3 WHERE id=$1", token, finished, result); err != nil {
		return err
	}
	if _, err = done.Exec(completeCtx, "DELETE FROM monitor_runs WHERE id IN (SELECT id FROM monitor_runs WHERE node_id=$1 AND finished>0 ORDER BY started DESC OFFSET 100)", id); err != nil {
		return err
	}
	return done.Commit(completeCtx)
}

func runMonitor(ctx context.Context, pool *pgxpool.Pool, once bool) error {
	if pool == nil {
		return errors.New("Go monitoring worker requires PostgreSQL")
	}
	for {
		err := monitorTick(ctx, pool)
		if once {
			return err
		}
		if err != nil && ctx.Err() == nil {
			log.Print("monitor tick failed")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(3 * time.Second):
		}
	}
}
