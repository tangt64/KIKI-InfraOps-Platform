package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
)

type gitPushConfig struct {
	Provider   string `json:"provider"`
	Repository string `json:"repository"`
	Key        string `json:"key"`
}

func (p gitPushConfig) authenticated(r *http.Request, body []byte) bool {
	if !peerName.MatchString(p.Key) || p.Repository == "" {
		return false
	}
	secret := os.Getenv("KIKI_GIT_PUSH_" + p.Key)
	if len(secret) < 32 {
		return false
	}
	switch p.Provider {
	case "github":
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		return hmac.Equal([]byte("sha256="+hex.EncodeToString(mac.Sum(nil))), []byte(r.Header.Get("X-Hub-Signature-256")))
	case "gitlab":
		return hmac.Equal([]byte(secret), []byte(r.Header.Get("X-Gitlab-Token")))
	}
	return false
}

// A push only requests a refetch of the registered source. Never use a
// repository URL, template, inventory, or branch supplied by the sender.
func (a *accounts) serveGitPush(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.Method != "POST" || r.URL.Path != "/api/events/git" {
		return false
	}
	name := r.URL.Query().Get("project")
	sources, err := gitSources()
	if err != nil {
		authError(w, 503, "프로젝트 설정 오류")
		return true
	}
	src := sources[name]
	p := src.Push
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		authError(w, 413, "이벤트 본문을 확인하세요.")
		return true
	}
	if src.Auto == nil || p == nil || !p.authenticated(r, body) {
		authError(w, 401, "이벤트 인증 실패")
		return true
	}
	var event struct {
		Ref, After string
		Deleted    bool
		Repository struct {
			FullName string `json:"full_name"`
		}
		Project struct {
			Path string `json:"path_with_namespace"`
		}
	}
	if json.Unmarshal(body, &event) != nil {
		authError(w, 400, "이벤트 형식 오류")
		return true
	}
	repo, push := event.Repository.FullName, r.Header.Get("X-GitHub-Event") == "push"
	if p.Provider == "gitlab" {
		repo, push = event.Project.Path, r.Header.Get("X-Gitlab-Event") == "Push Hook"
	}
	ref := "refs/heads/" + strings.TrimPrefix(src.Ref, "refs/heads/")
	if !push || event.Deleted || repo != p.Repository || src.Ref == "HEAD" || event.Ref != ref || strings.Trim(event.After, "0") == "" {
		writeJSON(w, 200, map[string]string{"status": "ignored"})
		return true
	}
	sum := sha256.Sum256(body)
	// While a fetch holds a lease, leave its expiry intact. The finishing
	// transaction will schedule a second pass for the newly arrived event.
	tag, err := a.roles.Exec(r.Context(), `INSERT INTO git_sync_state AS s(project,config_id,next_at,status,push_pending,push_digest)
 VALUES($1,$2,now(),'pending',true,$3) ON CONFLICT(project) DO UPDATE SET
 push_pending=true,push_digest=$3,next_at=CASE WHEN s.status='checking' THEN s.next_at ELSE now() END
 WHERE s.push_digest<>$3 OR s.config_id<>$2`, name, src.configID(), hex.EncodeToString(sum[:]))
	if err != nil {
		authError(w, 503, "이벤트 저장 실패")
		return true
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 200, map[string]string{"status": "duplicate"})
		return true
	}
	writeJSON(w, 202, map[string]string{"status": "queued"})
	return true
}
