package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

func (a *accounts) teamPolicy(r *http.Request) (string, error) {
	if raw := setting("KIKI_INVENTORY_TEAMS", ""); raw != "" {
		return raw, nil
	}
	if a.roles == nil {
		return "", errors.New("policy storage unavailable")
	}
	var raw string
	err := a.roles.QueryRow(r.Context(), "SELECT CASE WHEN enabled THEN teams::text ELSE '' END FROM inventory_policy WHERE singleton").Scan(&raw)
	return raw, err
}

type teamSettings struct {
	Revision int64                    `json:"revision"`
	Enabled  bool                     `json:"enabled"`
	Teams    map[string]inventoryTeam `json:"teams"`
}

func (a *accounts) serveTeamSettings(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.URL.Path != "/api/settings/teams" || (r.Method != "GET" && r.Method != "PUT") {
		return false
	}
	actor, ok := a.authorize(w, r, true)
	if !ok {
		return true
	}
	ctx := r.Context()
	env := setting("KIKI_INVENTORY_TEAMS", "")
	locked := env != "" || actor == "development" || actor == "internal-service"
	fail := func() bool { authError(w, 503, "팀 권한 설정을 확인하세요."); return true }
	var cfg teamSettings
	if r.Method == "GET" {
		source := "database"
		if env != "" {
			source = "environment"
			cfg.Enabled = true
			if _, valid := teamAllows(env, "", "", ""); !valid || json.Unmarshal([]byte(env), &cfg.Teams) != nil {
				return fail()
			}
		} else if err := a.roles.QueryRow(ctx, "SELECT revision,enabled,teams FROM inventory_policy WHERE singleton").Scan(&cfg.Revision, &cfg.Enabled, &cfg.Teams); err != nil {
			return fail()
		}
		writeJSON(w, 200, map[string]any{"policy": cfg, "source": source, "locked": locked, "inventories": inventoryNames()})
		return true
	}
	if locked {
		authError(w, 403, "환경 변수 정책 또는 공용 계정은 읽기 전용입니다.")
		return true
	}
	var input struct {
		Revision *int64                   `json:"revision"`
		Enabled  *bool                    `json:"enabled"`
		Teams    map[string]inventoryTeam `json:"teams"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	invalid := func() bool {
		authError(w, 422, "팀 이름, 사용자, 인벤토리 및 권한을 확인하세요.")
		return true
	}
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.Revision == nil || input.Enabled == nil || input.Teams == nil {
		return invalid()
	}
	raw, _ := json.Marshal(input.Teams)
	if _, valid := teamAllows(string(raw), "", "", ""); !valid {
		return invalid()
	}
	for name, t := range input.Teams {
		if name != strings.TrimSpace(name) || len(name) > 128 || len(t.Members) == 0 {
			return invalid()
		}
		for _, member := range t.Members {
			if member == "" || member != strings.TrimSpace(member) || member == "development" || member == "internal-service" || len(member) > 512 {
				return invalid()
			}
		}
	}
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return fail()
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, "UPDATE inventory_policy SET revision=revision+1,enabled=$1,teams=$2 WHERE singleton AND revision=$3", *input.Enabled, input.Teams, *input.Revision)
	if err != nil {
		return fail()
	}
	if tag.RowsAffected() != 1 {
		authError(w, 409, "다른 관리자가 먼저 저장했습니다. 새로고침 후 다시 확인하세요.")
		return true
	}
	state := "disabled"
	if *input.Enabled {
		state = "enabled"
	}
	_, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,status) VALUES($1,'teams.update',$2,$3)", actor, "inventory-policy", state)
	if err != nil || tx.Commit(ctx) != nil {
		return fail()
	}
	writeJSON(w, 200, map[string]int64{"revision": *input.Revision + 1})
	return true
}
