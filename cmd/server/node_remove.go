package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

func removeInventoryHost(group map[string]any, hostname string) int {
	removed := 0
	if hosts, ok := group["hosts"].(map[string]any); ok {
		if _, exists := hosts[hostname]; exists {
			delete(hosts, hostname)
			removed++
		}
	}
	if children, ok := group["children"].(map[string]any); ok {
		for _, child := range children {
			if mapping, ok := child.(map[string]any); ok {
				removed += removeInventoryHost(mapping, hostname)
			}
		}
	}
	return removed
}

func (a *accounts) serveNodeRemoval(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/nodes/"
	if a.roles == nil || r.Method != "DELETE" || !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	id := strings.TrimPrefix(r.URL.Path, prefix)
	if id == "" || strings.Contains(id, "/") {
		return false
	}
	user, ok := a.authorize(w, r, true)
	if !ok {
		return true
	}
	var input struct {
		Confirm string `json:"confirm_hostname"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if json.NewDecoder(r.Body).Decode(&input) != nil || input.Confirm == "" {
		authError(w, 422, "Confirmation required")
		return true
	}
	inventoryLock.Lock()
	defer inventoryLock.Unlock()
	ctx := r.Context()
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		authError(w, 503, "Node storage unavailable")
		return true
	}
	defer tx.Rollback(ctx)
	var inventory, hostname string
	if err = tx.QueryRow(ctx, "SELECT inventory,hostname FROM nodes WHERE node_id=$1 FOR UPDATE", id).Scan(&inventory, &hostname); err != nil {
		authError(w, 404, "이미 제거됐거나 등록되지 않은 서버입니다.")
		return true
	}
	if input.Confirm != hostname {
		authError(w, 400, "확인을 위해 서버 이름을 정확히 입력하세요.")
		return true
	}
	allowed := false
	for _, name := range inventoryNames() {
		if name == inventory {
			allowed = true
		}
	}
	if !allowed || !inventoryName.MatchString(inventory) || inventory == "." || inventory == ".." {
		authError(w, 409, "허용되지 않은 인벤토리입니다.")
		return true
	}
	path, err := inventoryPath(inventory)
	if err != nil {
		authError(w, 409, "Invalid inventory path")
		return true
	}
	original, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		authError(w, 500, "Inventory read failed")
		return true
	}
	var updated []byte
	removed := 0
	if err == nil {
		var doc map[string]any
		if yaml.Unmarshal(original, &doc) != nil {
			authError(w, 409, "인벤토리 형식을 확인하세요.")
			return true
		}
		root, ok := doc["all"].(map[string]any)
		if !ok {
			authError(w, 409, "인벤토리 형식을 확인하세요.")
			return true
		}
		removed = removeInventoryHost(root, hostname)
		if removed > 0 {
			updated, err = yaml.Marshal(doc)
			if err != nil {
				authError(w, 500, "Inventory serialization failed")
				return true
			}
		}
	}
	detail, _ := json.Marshal(map[string]any{"inventory": inventory, "hostname": hostname, "removed_entries": removed, "history_preserved": true})
	if _, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,user_token_hint,source,action,target,prompt,job_id,status,detail,transcript_path) VALUES($1,'','web','node-registration-remove',$2,'','','completed',$3,'')", user, id, string(detail)); err != nil {
		authError(w, 503, "Audit storage unavailable")
		return true
	}
	if _, err = tx.Exec(ctx, "DELETE FROM nodes WHERE node_id=$1", id); err != nil {
		authError(w, 503, "Node removal failed")
		return true
	}
	if removed > 0 {
		current, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(current, original) {
			authError(w, 409, "인벤토리가 변경됐습니다. 새로고침 후 다시 시도하세요.")
			return true
		}
		if err = writeInventory(path, updated); err != nil {
			authError(w, 500, "Inventory write failed")
			return true
		}
	}
	if err = tx.Commit(ctx); err != nil {
		if removed > 0 {
			if current, e := os.ReadFile(path); e == nil && bytes.Equal(current, updated) {
				_ = writeInventory(path, original)
			}
		}
		authError(w, 503, "Node removal failed")
		return true
	}
	writeJSON(w, 200, map[string]any{"ok": true, "node_id": id, "removed_entries": removed, "message": "서버 등록을 제거했습니다. 실제 서버와 기존 작업·로그 이력은 유지됩니다."})
	return true
}
