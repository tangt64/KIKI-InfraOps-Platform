package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type gitAuto struct {
	Owner     string `json:"owner"`
	Inventory string `json:"inventory"`
	Group     string `json:"group"`
	Seconds   int    `json:"seconds"`
}

func (s gitSource) configID() string {
	data, _ := json.Marshal(s)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (a *accounts) runGitSync(ctx context.Context) {
	for ctx.Err() == nil {
		sources, err := gitSources()
		if err != nil {
			log.Print("git sync configuration unavailable")
		}
		for name, src := range sources {
			if src.Auto != nil && ctx.Err() == nil {
				if err := a.syncProject(ctx, name, src); err != nil && ctx.Err() == nil {
					log.Print("git sync storage unavailable")
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

func (a *accounts) gitAllowed(ctx context.Context, c gitAuto) bool {
	if c.Owner == "" || !slices.Contains(inventoryNames(), c.Inventory) || !inventoryName.MatchString(c.Group) || c.Group == "all" {
		return false
	}
	if c.Owner == "development" {
		if enabled("PLATFORM_REQUIRE_AUTH", "true") {
			return false
		}
	} else if a.role(ctx, c.Owner) == "viewer" {
		return false
	}
	policy, err := a.teamPolicy((&http.Request{}).WithContext(ctx))
	allowed, valid := teamAllows(policy, c.Owner, c.Inventory, "validate")
	return err == nil && valid && allowed
}

// Claim briefly, fetch outside the transaction and fence late results by lease.
func (a *accounts) syncProject(ctx context.Context, name string, src gitSource) error {
	c := *src.Auto
	key := src.configID()
	var lease int64
	var last string
	err := a.roles.QueryRow(ctx, `INSERT INTO git_sync_state AS s(project,config_id,next_at,status)
 VALUES($1,$2,now()+interval '3 minutes','checking')
 ON CONFLICT(project) DO UPDATE SET lease=s.lease+1,config_id=$2,next_at=excluded.next_at,status='checking',push_pending=false,
 push_digest=CASE WHEN s.config_id=$2 THEN s.push_digest ELSE '' END,
 last_commit=CASE WHEN s.config_id=$2 THEN s.last_commit ELSE '' END,
 revision=CASE WHEN s.config_id=$2 THEN s.revision END,checked_at=CASE WHEN s.config_id=$2 THEN s.checked_at END
 WHERE s.next_at<=now() OR s.config_id<>$2 RETURNING lease,last_commit`, name, key).Scan(&lease, &last)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	status := "invalid_config"
	var v builderRevision
	if c.Seconds >= 60 && c.Seconds <= 86400 && filepath.IsAbs(src.Repo) {
		status = "denied"
		if a.gitAllowed(ctx, c) {
			v, err = src.fetch(ctx, gitSelection{Project: name, Inventory: c.Inventory, Group: c.Group})
			switch {
			case err != nil:
				status = "fetch_failed"
			case v.Commit == last:
				status = "unchanged"
			default:
				status = "invalid"
				if _, err = validateRevision(ctx, v); err == nil {
					status = "updated"
				}
			}
		}
	}
	current, e := gitSources()
	if e != nil || current[name].configID() != key {
		return nil
	}
	if status == "updated" && !a.gitAllowed(ctx, c) {
		status = "denied"
	}
	tx, err := a.roles.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE git_sync_state SET status=$3,checked_at=now(),next_at=CASE WHEN push_pending THEN now() ELSE now()+$4::integer*interval '1 second' END WHERE project=$1 AND lease=$2`, name, lease, status, min(86400, max(60, c.Seconds)))
	if err != nil || tag.RowsAffected() != 1 {
		return err
	}
	if status == "updated" {
		err = tx.QueryRow(ctx, insertRevision, c.Owner, v.Title, v.Inventory, v.Group, v.Blocks, v.Dialogue, v.Commit, v.File).Scan(&v.ID)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE git_sync_state SET last_commit=$2,revision=$3 WHERE project=$1", name, v.Commit, v.ID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO activity_logs(username,action,target,status) VALUES($1,'git.sync',$2,'updated')", c.Owner, name); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (a *accounts) gitStatus(w http.ResponseWriter, r *http.Request, user string, sources map[string]gitSource) bool {
	name := r.URL.Query().Get("status")
	src := sources[name]
	if src.Auto == nil || src.Auto.Owner != user {
		writeJSON(w, 200, map[string]string{"status": "manual"})
		return true
	}
	var data json.RawMessage
	err := a.roles.QueryRow(r.Context(), `SELECT json_build_object('status',status,'checked',checked_at,'revision',revision,'commit',last_commit,'push_pending',push_pending) FROM git_sync_state WHERE project=$1 AND config_id=$2`, name, src.configID()).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, map[string]string{"status": "pending"})
		return true
	}
	if err != nil {
		authError(w, 503, "자동 동기화 상태를 확인하지 못했습니다.")
		return true
	}
	writeJSON(w, 200, data)
	return true
}
