package main

import (
	"context"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"
)

type chartDay struct {
	Date                                     string
	Success, Failed, Other, Total            int
	SuccessHeight, FailedHeight, OtherHeight float64
}
// Embedded by the Linux release build.
var buildVersion = "dev"

func releaseVersion() string {
	return strings.TrimPrefix(setting("KIKI_RELEASE", buildVersion), "v")
}

func (dashboardData) Version() string {
	if v := releaseVersion(); v != "" && v != "dev" {
		return "v" + v
	}
	return "dev"
}

type dashboardData struct {
	Now                                       string
	Days                                      int
	Servers, Healthy, Alerts, Faults, Unknown int
	Total, Success, Failed, Other             int
	HealthyPercent                            int
	RingStyle                                 template.CSS
	Series                                    []chartDay
	Recent                                    []jobRecord
}

func jobStatusLabel(status string) string {
	labels := map[string]string{"SUCCESS": "성공", "FAILED": "실행 실패", "VALIDATION_FAILED": "검증 실패", "DRYRUN_FAILED": "모의 실행 실패", "RUNNING": "실행 중", "CREATED": "생성", "GENERATED": "생성 완료", "VALIDATED": "검증 완료", "DRYRUN_OK": "모의 실행 완료", "APPROVED": "승인 완료"}
	if label, ok := labels[status]; ok {
		return label
	}
	return status
}

func (a *accounts) dashboardData(ctx context.Context, period string) (dashboardData, error) {
	d := dashboardData{Days: 7, Now: time.Now().UTC().Format("2006.01.02  15:04"), Series: []chartDay{}, Recent: []jobRecord{}}
	if period == "14" {
		d.Days = 14
	}
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -d.Days+1)
	positions := map[string]int{}
	for i := 0; i < d.Days; i++ {
		day := start.AddDate(0, 0, i)
		positions[day.Format("2006-01-02")] = i
		d.Series = append(d.Series, chartDay{Date: day.Format("01/02")})
	}
	rows, err := a.roles.Query(ctx, "SELECT created_at,status FROM jobs WHERE created_at >= $1", start)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var created time.Time
		var status string
		if err = rows.Scan(&created, &status); err != nil {
			break
		}
		index, ok := positions[created.UTC().Format("2006-01-02")]
		if !ok {
			continue
		}
		day := &d.Series[index]
		day.Total++
		d.Total++
		if status == "SUCCESS" {
			day.Success++
			d.Success++
		} else if strings.HasSuffix(status, "FAILED") {
			day.Failed++
			d.Failed++
		} else {
			day.Other++
			d.Other++
		}
	}
	rows.Close()
	if err != nil {
		return d, err
	}
	if rows.Err() != nil {
		return d, rows.Err()
	}
	peak := 1
	for _, day := range d.Series {
		peak = max(peak, day.Total)
	}
	for i := range d.Series {
		day := &d.Series[i]
		day.SuccessHeight = 80 * float64(day.Success) / float64(peak)
		day.FailedHeight = 80 * float64(day.Failed) / float64(peak)
		day.OtherHeight = 80 * float64(day.Other) / float64(peak)
	}
	stale, err := strconv.Atoi(setting("NODE_STALE_MINUTES", "15"))
	if err != nil {
		stale = 15
	}
	rows, err = a.roles.Query(ctx, "SELECT CASE WHEN last_seen_at<$1 THEN 'stale' ELSE health_status END,COUNT(*) FROM nodes GROUP BY 1", now.Add(-time.Duration(max(1, stale))*time.Minute))
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var status string
		var count int
		if err = rows.Scan(&status, &count); err != nil {
			break
		}
		d.Servers += count
		switch status {
		case "healthy":
			d.Healthy += count
		case "warning", "degraded":
			d.Alerts += count
		case "critical", "unreachable":
			d.Faults += count
		default:
			d.Unknown += count
		}
	}
	rows.Close()
	if err != nil {
		return d, err
	}
	if rows.Err() != nil {
		return d, rows.Err()
	}
	if d.Servers > 0 {
		healthy := 100 * float64(d.Healthy) / float64(d.Servers)
		warning := healthy + 100*float64(d.Alerts)/float64(d.Servers)
		known := 100 - 100*float64(d.Unknown)/float64(d.Servers)
		d.HealthyPercent = int(healthy + .5)
		d.RingStyle = template.CSS(fmt.Sprintf("--a:%.3f%%;--b:%.3f%%;--c:%.3f%%", healthy, warning, known))
	}
	rows, err = a.roles.Query(ctx, "SELECT "+jobColumns+" FROM jobs ORDER BY created_at DESC,id DESC LIMIT 6")
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return d, err
		}
		d.Recent = append(d.Recent, job)
	}
	return d, rows.Err()
}
