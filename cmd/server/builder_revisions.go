package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type builderRevision struct {
	Commit    string         `json:"git_commit,omitempty"`
	File      string         `json:"git_file,omitempty"`
	ID        int64          `json:"id"`
	Title     string         `json:"title"`
	Inventory string         `json:"inventory"`
	Group     string         `json:"group"`
	Created   time.Time      `json:"created_at"`
	Blocks    []builderBlock `json:"blocks,omitempty"`
	Dialogue  []string       `json:"dialogue,omitempty"`
}

func (a *accounts) serveDraftRevisions(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.URL.Path != "/api/builder/revisions" || (r.Method != "GET" && r.Method != "POST") {
		return false
	}
	owner, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	unavailable := func() bool { authError(w, 503, "저장된 조립 버전을 확인할 수 없습니다."); return true }
	if r.Method == "GET" {
		if key := r.URL.Query().Get("id"); key != "" {
			id, err := strconv.ParseInt(key, 10, 64)
			var v builderRevision
			if err != nil || a.roles.QueryRow(ctx, "SELECT id,title,inventory,group_name,created_at,blocks,dialogue,git_commit,git_file FROM builder_revisions WHERE id=$1 AND owner=$2", id, owner).Scan(&v.ID, &v.Title, &v.Inventory, &v.Group, &v.Created, &v.Blocks, &v.Dialogue, &v.Commit, &v.File) != nil {
				authError(w, 404, "저장 버전을 찾을 수 없습니다.")
				return true
			}
			if r.URL.Query().Get("render") == "1" {
				if !a.inventoryAccess(w, r, owner, v.Inventory, "validate") {
					return true
				}
				result, err := builderYAML(builderInput{Title: v.Title, Inventory: v.Inventory, Group: v.Group, Blocks: v.Blocks, schema: builderSchemaLoader(ctx)})
				if err != nil {
					authError(w, 422, "현재 모듈 문서로 버전을 재구성할 수 없습니다.")
					return true
				}
				if len(result.Files) == 0 {
					result.Files = []generatedFile{{Path: "playbook.yml", Content: result.YAML}}
				}
				for i := range result.Files {
					result.Files[i].Content = redactText(result.Files[i].Content)
				}
				writeJSON(w, 200, map[string]any{"files": result.Files, "target": v.Inventory + "/" + v.Group, "commit": v.Commit})
				return true
			}
			writeJSON(w, 200, v)
			return true
		}
		rows, err := a.roles.Query(ctx, "SELECT id,title,inventory,group_name,created_at,git_commit,git_file FROM builder_revisions WHERE owner=$1 AND (NOT $2::boolean OR git_commit<>'') ORDER BY id DESC LIMIT 100", owner, r.URL.Query().Get("source") == "git")
		if err != nil {
			return unavailable()
		}
		defer rows.Close()
		items := []builderRevision{}
		for rows.Next() {
			var v builderRevision
			if rows.Scan(&v.ID, &v.Title, &v.Inventory, &v.Group, &v.Created, &v.Commit, &v.File) != nil {
				return unavailable()
			}
			items = append(items, v)
		}
		if rows.Err() != nil {
			return unavailable()
		}
		writeJSON(w, 200, items)
		return true
	}
	var v builderRevision
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&v) != nil || len(v.Dialogue) > 60 || !slices.Contains(inventoryNames(), v.Inventory) {
		authError(w, 422, "조립 대상과 대화 길이를 확인하세요.")
		return true
	}
	return a.saveRevision(w, r, owner, v, false)
}

func validateRevision(ctx context.Context, v builderRevision) (string, error) {
	if v.Commit != "" || v.File != "" {
		if !regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`).MatchString(v.Commit) || len(v.File) > 512 || path.Clean(v.File) != v.File || strings.HasPrefix(v.File, "..") || path.IsAbs(v.File) || strings.ContainsAny(v.File, ":\\\r\n\x00") || !strings.HasSuffix(v.File, ".yml") || redactText(v.File) != v.File {
			return "", errors.New("Git 커밋과 프로젝트 파일 경로를 확인하세요.")
		}
	}
	in := builderInput{Title: v.Title, Group: v.Group, Inventory: v.Inventory, Blocks: v.Blocks, schema: builderSchemaLoader(ctx)}
	result, err := builderYAML(in)
	if err != nil {
		return "", err
	}
	for _, block := range v.Blocks {
		encoded, _ := json.Marshal(block)
		if containsPrivateField(block.Options) || redactText(string(encoded)) != string(encoded) || privateField.MatchString(block.Value) {
			return "", errors.New("인증 정보가 포함된 작업은 버전으로 저장할 수 없습니다.")
		}
	}
	if redactText(v.Title) != v.Title {
		return "", errors.New("작업 이름에 인증 정보를 넣지 마세요.")
	}
	for i, line := range v.Dialogue {
		v.Dialogue[i] = redactText(boundText(strings.TrimSpace(line), 4000))
	}
	return result.YAML, nil
}

const insertRevision = "INSERT INTO builder_revisions(owner,title,inventory,group_name,blocks,dialogue,git_commit,git_file) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id"

func (a *accounts) saveRevision(w http.ResponseWriter, r *http.Request, owner string, v builderRevision, preview bool) bool {
	ctx := r.Context()
	if (v.Commit != "" || v.File != "") && !a.inventoryAccess(w, r, owner, v.Inventory, "validate") {
		return true
	}
	yaml, err := validateRevision(ctx, v)
	if err != nil {
		authError(w, 422, err.Error())
		return true
	}
	if preview {
		writeJSON(w, 200, map[string]string{"commit": v.Commit, "yaml": yaml, "file": v.File})
		return true
	}
	err = a.roles.QueryRow(ctx, insertRevision, owner, v.Title, v.Inventory, v.Group, v.Blocks, v.Dialogue, v.Commit, v.File).Scan(&v.ID)
	if err != nil {
		authError(w, 503, "조립 버전을 저장하지 못했습니다.")
		return true
	}
	writeJSON(w, 201, map[string]int64{"id": v.ID})
	return true
}
