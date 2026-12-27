package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
)

type inventoryTeam struct {
	Members []string            `json:"members"`
	Grants  map[string][]string `json:"grants"`
}

// Team grants narrow the platform role. An empty configured map denies all.
func teamAllows(raw, actor, inventory, action string) (bool, bool) {
	if raw == "" {
		return true, true
	}
	var teams map[string]inventoryTeam
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&teams) != nil || teams == nil || decoder.Decode(new(any)) != io.EOF {
		return false, false
	}
	allowed := false
	for name, team := range teams {
		if strings.TrimSpace(name) == "" || team.Members == nil || team.Grants == nil {
			return false, false
		}
		for inv, ops := range team.Grants {
			if !inventoryName.MatchString(inv) || inv == "." || inv == ".." {
				return false, false
			}
			for _, op := range ops {
				switch op {
				case "validate", "dryrun", "approve", "run", "collect":
				default:
					return false, false
				}
			}
		}
		if actor != "" && actor != "development" && actor != "internal-service" && slices.Contains(team.Members, actor) && slices.Contains(team.Grants[inventory], action) {
			allowed = true
		}
	}
	return allowed, true
}

func (a *accounts) inventoryAccess(w http.ResponseWriter, r *http.Request, actor, inventory, action string) bool {
	raw, err := a.teamPolicy(r)
	if err != nil {
		authError(w, 503, "팀 권한 저장소를 확인하세요.")
		return false
	}
	ok, valid := teamAllows(raw, actor, inventory, action)
	if ok {
		return true
	}
	_, _ = a.roles.Exec(r.Context(), "INSERT INTO activity_logs(username,action,target,status) VALUES($1,$2,$3,'denied')", actor, "inventory."+action, inventory)
	if !valid {
		authError(w, 503, "인벤토리 팀 권한 설정을 확인하세요.")
	} else {
		authError(w, 403, "이 인벤토리에서 해당 작업을 수행할 팀 권한이 없습니다.")
	}
	return false
}
