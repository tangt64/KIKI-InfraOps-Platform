package main

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type probeReading struct {
	Host   string    `json:"host"`
	Port   int       `json:"port"`
	Status int       `json:"status"`
	At     time.Time `json:"at"`
	Line   int       `json:"line"`
}

var resultHost = regexp.MustCompile(`^(ok|fatal): \[([A-Za-z0-9_.:-]+)\](?:: FAILED!)? => \{`)

// Use the actual Ansible result block, not an error preamble or task title.
func probeReadings(events []incidentEvent) []probeReading {
	readings := []probeReading{}
	host := ""
	task := false
	for _, e := range events {
		if e.Attributes["file"] != "run.log" {
			continue
		}
		msg := e.Message
		if strings.HasPrefix(msg, "TASK [") || strings.HasPrefix(msg, "PLAY ") {
			host = ""
			task = strings.HasPrefix(msg, "TASK [") && strings.Contains(msg, "http_health · HTTP 200]")
			continue
		}
		if !task {
			continue
		}
		if strings.Contains(msg, ": [") || msg == "}" {
			host = ""
			if m := resultHost.FindStringSubmatch(msg); m != nil {
				host = m[2]
			}
		}
		if host == "" {
			continue
		}
		m := probeResult.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		port, _ := strconv.Atoi(m[2])
		code, _ := strconv.Atoi(m[3])
		stamp, _ := e.Attributes["received_at"].(string)
		at, _ := time.Parse(time.RFC3339Nano, stamp)
		line, _ := e.Attributes["line"].(int)
		if port > 0 && port <= 65535 && (code == -1 || code >= 100 && code <= 599) && (m[1] == "passed") == (code == 200) {
			readings = append(readings, probeReading{host, port, code, at, line})
		}
		host = ""
	}
	return readings
}

type probeDelta struct {
	Before *probeReading `json:"before"`
	After  *probeReading `json:"after"`
	Change string        `json:"change"`
}

func compareProbes(before, after []probeReading, cutoff time.Time) []*probeDelta {
	type key struct {
		host string
		port int
	}
	pairs := map[key]*probeDelta{}
	rows := []*probeDelta{}
	for side, readings := range [][]probeReading{before, after} {
		for _, reading := range readings {
			k := key{reading.Host, reading.Port}
			p := pairs[k]
			if p == nil {
				p = &probeDelta{}
				pairs[k] = p
				rows = append(rows, p)
			}
			if side == 0 {
				p.Before = &reading
			} else {
				p.After = &reading
			}
		}
	}
	for _, p := range rows {
		a, b := p.Before, p.After
		switch {
		case a == nil:
			p.Change = "이전 점검 없음"
		case b == nil:
			p.Change = "이후 점검 없음"
		case a.At.IsZero() || b.At.IsZero():
			p.Change = "수신 시각 확인 불가"
		case a.At.After(cutoff) || !b.At.After(cutoff):
			p.Change = "진단 전후 순서 확인 불가"
		case a.Status == b.Status:
			p.Change = "변화 없음"
		case b.Status == 200:
			p.Change = "200 응답 확인"
		case b.Status == -1:
			p.Change = "응답 없음"
		case a.Status == 200:
			p.Change = "상태 점검 실패"
		default:
			p.Change = "응답 코드 변경"
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		get := func(p *probeDelta) *probeReading {
			if p.Before != nil {
				return p.Before
			}
			return p.After
		}
		a, b := get(rows[i]), get(rows[j])
		if a.Host == b.Host {
			return a.Port < b.Port
		}
		return a.Host < b.Host
	})
	return rows
}
