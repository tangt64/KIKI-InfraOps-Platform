package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

var peerName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,47}$`)

func (a *accounts) serveRunnerPeers(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.URL.Path != "/api/runners/peers" {
		return false
	}
	if r.Method == "GET" {
		if _, ok := a.authorize(w, r, false); !ok {
			return true
		}
		rows, err := a.roles.Query(r.Context(), `SELECT json_build_object('name',name,'pool',pool,'status',CASE WHEN heartbeat>now()-interval '90 seconds' THEN 'ONLINE' ELSE 'OFFLINE' END,'cpu',cpu_count,'load',load_one,'memory',available_mb,'disk',disk_mb,'last',heartbeat) FROM runner_peers ORDER BY pool,name`)
		if err != nil {
			authError(w, 503, "Runner storage unavailable")
			return true
		}
		defer rows.Close()
		result := []json.RawMessage{}
		for rows.Next() {
			var v json.RawMessage
			if rows.Scan(&v) != nil {
				authError(w, 503, "Invalid peer")
				return true
			}
			result = append(result, v)
		}
		if rows.Err() != nil {
			authError(w, 503, "Runner storage unavailable")
			return true
		}
		writeJSON(w, 200, result)
		return true
	}
	if r.Method != "POST" {
		return false
	}
	var h struct {
		Name, Pool   string
		CPU          int
		Memory, Disk int64
		Load         float64
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if json.NewDecoder(r.Body).Decode(&h) != nil || !peerName.MatchString(h.Name) || !peerName.MatchString(h.Pool) || h.CPU < 1 || h.CPU > 65536 || h.Memory < 0 || h.Disk < 0 || h.Load < 0 {
		authError(w, 400, "Invalid heartbeat")
		return true
	}
	h.Name = strings.ToUpper(h.Name)
	secret := setting("KIKI_PEER_TOKEN_"+h.Name, "")
	if len(secret) < 32 || subtle.ConstantTimeCompare([]byte("Bearer "+secret), []byte(r.Header.Get("Authorization"))) != 1 {
		authError(w, 401, "Runner authentication failed")
		return true
	}
	_, err := a.roles.Exec(r.Context(), `INSERT INTO runner_peers(name,pool,heartbeat,cpu_count,available_mb,disk_mb,load_one) VALUES($1,$2,now(),$3,$4,$5,$6)
 ON CONFLICT(name) DO UPDATE SET heartbeat=now(),pool=excluded.pool,cpu_count=excluded.cpu_count,available_mb=excluded.available_mb,disk_mb=excluded.disk_mb,load_one=excluded.load_one`, h.Name, h.Pool, h.CPU, h.Memory, h.Disk, h.Load)
	if err != nil {
		authError(w, 503, "Runner storage unavailable")
		return true
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
	return true
}
