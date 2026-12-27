package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/jackc/pgx/v5"
)

func routeSignature(r runnerRoute) string {
	b, _ := json.Marshal(r)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Hold a session lock, not a transaction or a connection from the HTTP pool.
// PostgreSQL releases the lock when the controller process disappears.
func (a *accounts) lockExecution(ctx context.Context, job string) (func(), error) {
	conn, err := pgx.ConnectConfig(ctx, a.roles.Config().ConnConfig.Copy())
	if err != nil {
		return nil, err
	}
	release := func() { _ = conn.Close(context.Background()) }
	var owner bool
	if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1, 825419))", job).Scan(&owner); err != nil || !owner {
		release()
		return nil, errors.New("cannot own job")
	}
	return release, nil
}

type recoveryResponse struct {
	header http.Header
	status int
}

func (w *recoveryResponse) Header() http.Header         { return w.header }
func (w *recoveryResponse) WriteHeader(code int)        { w.status = code }
func (w *recoveryResponse) Write(p []byte) (int, error) { return len(p), nil }

func (a *accounts) restoreExecutions(ctx context.Context) {
	// Never infer a recoverable job from today's settings alone.
	rows, err := a.roles.Query(ctx, `SELECT id,job_id,operation,recovery_actor FROM runner_queue
 WHERE state IN ('QUEUED','RUNNING') AND recovery_actor IS NOT NULL
 AND operation IN ('dryrun','run') ORDER BY id`)
	if err != nil {
		log.Printf("runner restore scan failed: %v", err)
		return
	}
	type item struct {
		id             int64
		job, op, actor string
	}
	var pending []item
	for rows.Next() {
		var i item
		if err = rows.Scan(&i.id, &i.job, &i.op, &i.actor); err != nil {
			rows.Close()
			log.Print(err)
			return
		}
		pending = append(pending, i)
	}
	rows.Close()
	if rows.Err() != nil {
		log.Print(rows.Err())
		return
	}
	for _, i := range pending {
		j, err := scanJob(a.roles.QueryRow(ctx, "SELECT "+jobColumns+" FROM jobs WHERE job_id=$1", i.job))
		if err != nil {
			continue
		}
		resume := j.Status == "RUNNING" || j.Status == "RESULT_UNKNOWN"
		if !resume && j.Status != "QUEUED" {
			continue
		}
		go func() {
			w := &recoveryResponse{header: make(http.Header)}
			r, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/api/jobs/"+i.job+"/"+i.op, nil)
			if !resume && (a.role(ctx, i.actor) == "viewer" || !a.inventoryAccess(w, r, i.actor, j.Inventory, i.op)) {
				log.Printf("restore held for permissions: %s", i.job)
				return
			}
			// A running row can only attach to its existing peer. Only an unclaimed
			// queued row may enter normal admission and the approval recheck.
			if !a.executeJob(w, r, j, i.actor, i.op, false, resume, i.id) || w.status >= 400 {
				log.Printf("restore skipped or held: %s HTTP %d", i.job, w.status)
			}
		}()
	}
}
