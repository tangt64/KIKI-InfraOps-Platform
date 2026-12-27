package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kiki-ops/internal/gitproject"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type gitSource struct {
	Push   *gitPushConfig `json:"push,omitempty"`
	Auto   *gitAuto       `json:"auto,omitempty"`
	Repo   string         `json:"repo"`
	Remote string         `json:"remote"`
	Ref    string         `json:"ref"`
	File   string         `json:"file"`
}
type gitSelection struct {
	Project   string `json:"project"`
	Inventory string `json:"inventory"`
	Group     string `json:"group"`
	Pin       string `json:"pin"`
}

var gitMoved = errors.New("preview commit changed")

func (src gitSource) fetch(ctx context.Context, in gitSelection) (builderRevision, error) {
	var v builderRevision
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var cfg gitproject.File
	var sha string
	var err error
	if src.Remote == "" {
		cfg, sha, err = gitproject.Read(ctx, src.Repo, src.Ref, src.File)
	} else {
		cfg, sha, err = gitproject.Remote(ctx, src.Repo, src.Remote, src.Ref, src.File)
	}
	if err != nil {
		return v, err
	}
	if in.Pin != "" && sha != in.Pin {
		return v, gitMoved
	}
	data, err := json.Marshal(cfg.Blocks)
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &v.Blocks) != nil {
		return v, errors.New("unsupported project blocks")
	}
	v.Title = fmt.Sprintf("%s [%s]", cfg.Title, sha[:12])
	v.Inventory, v.Group, v.Commit, v.File = in.Inventory, in.Group, sha, src.File
	v.Dialogue = []string{"Git · " + in.Project + " · " + src.Ref}
	return v, nil
}

func gitSources() (map[string]gitSource, error) {
	var sources map[string]gitSource
	config := setting("KIKI_GIT_PROJECTS", "")
	if config == "" && runtime.GOOS == "linux" {
		data, err := os.ReadFile("/etc/kiki-ops/git-projects.json")
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		config = string(data)
	}
	if config == "" {
		config = "{}"
	}
	if json.Unmarshal([]byte(config), &sources) != nil || sources == nil {
		return nil, errors.New("invalid git configuration")
	}
	return sources, nil
}

func (a *accounts) serveGitProjects(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.URL.Path != "/api/builder/git" || (r.Method != "GET" && r.Method != "POST") {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	sources, err := gitSources()
	if err != nil {
		authError(w, 503, "Git 프로젝트 설정 오류")
		return true
	}
	if r.Method == "GET" {
		if r.URL.Query().Has("status") {
			return a.gitStatus(w, r, user, sources)
		}
		names := []string{}
		for name := range sources {
			names = append(names, name)
		}
		slices.Sort(names)
		writeJSON(w, 200, names)
		return true
	}
	var in gitSelection
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || !slices.Contains(inventoryNames(), in.Inventory) || strings.TrimSpace(in.Group) == "" || in.Group == "all" {
		authError(w, 422, "프로젝트와 대상 그룹을 확인하세요.")
		return true
	}
	src, ok := sources[in.Project]
	if !ok || !filepath.IsAbs(src.Repo) {
		authError(w, 404, "허용된 프로젝트가 아닙니다.")
		return true
	}
	if !a.inventoryAccess(w, r, user, in.Inventory, "validate") {
		return true
	}
	v, err := src.fetch(r.Context(), in)
	if errors.Is(err, gitMoved) {
		authError(w, 409, "커밋이 변경됐습니다. 다시 미리보세요.")
		return true
	}
	if err != nil {
		authError(w, 422, "Git 저장소 연결, 버전과 프로젝트 파일을 확인하세요.")
		return true
	}
	return a.saveRevision(w, r, user, v, in.Pin == "")
}
