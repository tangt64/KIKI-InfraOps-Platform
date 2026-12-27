package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Do not retain URLs (which can contain credentials) or redirect pending events
// to another destination after a configuration change.
type noticeChannel struct {
	name, raw string
	mail      *smtpConfig
}

func noticeChannels() []noticeChannel {
	channels := []noticeChannel{{name: "Webhook", raw: setting("KIKI_WEBHOOK_URL", "")}, {name: "Slack", raw: setting("KIKI_SLACK_WEBHOOK_URL", "")}, {name: "Teams", raw: setting("KIKI_TEAMS_WEBHOOK_URL", "")}}
	if url := setting("KIKI_DISCORD_WEBHOOK_URL", ""); url != "" {
		channels = append(channels, noticeChannel{name: "Discord", raw: url})
	}
	if m := smtpSettings(); m.addr != "" {
		channels = append(channels, noticeChannel{name: "Email", raw: m.addr + "\x00" + m.from + "\x00" + m.to, mail: m})
	}
	return channels
}
func destinations() []string {
	keys := []string{}
	for _, c := range noticeChannels() {
		if key := c.key(); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}
func (c noticeChannel) key() string {
	raw := c.raw
	if raw == "" {
		return ""
	}
	if c.name != "Webhook" {
		raw = c.name + "\x00" + raw
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
}

func (c noticeChannel) endpoint() string {
	if c.mail != nil {
		if c.mail.valid() {
			return c.mail.addr
		}
		return ""
	}
	raw := c.raw
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return ""
	}
	return raw
}

func scheduleNotice(ctx context.Context, tx pgx.Tx, resource, state string) error {
	for _, dest := range destinations() {
		if _, err := tx.Exec(ctx, "INSERT INTO webhook_events(destination,kind,resource,status) VALUES($1,'schedule',$2,$3)", dest, resource, state); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

type webhookEvent struct {
	ID       int64     `json:"id"`
	Kind     string    `json:"kind"`
	Resource string    `json:"resource"`
	Status   string    `json:"status"`
	Created  time.Time `json:"created_at"`
}

func (c noticeChannel) payload(e webhookEvent) []byte {
	var data any = e
	kind := map[string]string{"run": "실행", "dryrun": "모의 실행", "schedule": "예약"}[e.Kind]
	text := fmt.Sprintf("KIKI Ops · %s · %s\n%s · %s", kind, e.Status, e.Resource, e.Created.UTC().Format(time.RFC3339))
	switch c.name {
	case "Discord":
		data = map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case "Slack":
		data = map[string]any{"text": text, "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}
	case "Teams":
		card := map[string]any{"type": "AdaptiveCard", "version": "1.2", "body": []any{map[string]any{"type": "TextBlock", "text": text, "wrap": true}}}
		data = map[string]any{"type": "message", "attachments": []any{map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card}}}
	}
	body, _ := json.Marshal(data)
	return body
}

func (c noticeChannel) deliver(ctx context.Context, pool *pgxpool.Pool, client http.Client) (bool, error) {
	target := c.endpoint()
	if target == "" {
		return false, errors.New("invalid webhook configuration")
	}
	var e webhookEvent
	var attempt int
	// Reserve a row for longer than the network timeout, without holding a DB connection during delivery.
	err := pool.QueryRow(ctx, `WITH candidate AS (
 SELECT id FROM webhook_events WHERE destination=$1 AND delivered_at IS NULL AND attempts<5 AND due<=now()
 ORDER BY due,id LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE webhook_events w SET attempts=attempts+1,response_code=NULL,due=now()+interval '60 seconds'
 FROM candidate c WHERE w.id=c.id RETURNING w.id,w.kind,w.resource,w.status,w.created_at,w.attempts`, c.key()).Scan(&e.ID, &e.Kind, &e.Resource, &e.Status, &e.Created, &attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	delay := 15 << (attempt - 1)
	code := 0
	if c.mail != nil {
		if c.mail.send(ctx, e) == nil {
			code = 250
		}
	} else {
		code, delay = c.sendHTTP(ctx, client, target, e, delay)
	}
	_, err = pool.Exec(ctx, `UPDATE webhook_events SET response_code=$2,
 delivered_at=CASE WHEN $2 BETWEEN 200 AND 299 THEN now() END,
 due=now()+make_interval(secs=>$3) WHERE id=$1 AND attempts=$4`, e.ID, code, delay, attempt)
	return true, err
}

func (c noticeChannel) sendHTTP(ctx context.Context, client http.Client, target string, e webhookEvent, delay int) (int, int) {
	body := c.payload(e)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, delay
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", fmt.Sprintf("kiki-%d-%d", e.ID, e.Created.UnixMicro()))
	if token := setting("KIKI_WEBHOOK_TOKEN", ""); c.name == "Webhook" && token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client.Timeout = 8 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	code := 0
	if res, err := client.Do(req); err == nil {
		code = res.StatusCode
		if code == 429 || code == 503 {
			value := res.Header.Get("Retry-After")
			if seconds, err := strconv.Atoi(value); err == nil {
				delay = max(delay, min(86400, seconds))
			} else if deadline, err := http.ParseTime(value); err == nil {
				delay = max(delay, min(86400, int(time.Until(deadline).Seconds())+1))
			}
		}
		res.Body.Close()
	}
	return code, delay
}

func (c noticeChannel) run(ctx context.Context, pool *pgxpool.Pool) {
	for ctx.Err() == nil {
		sent, err := c.deliver(ctx, pool, http.Client{})
		if err != nil && ctx.Err() == nil {
			log.Print("webhook queue unavailable")
		}
		if sent && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (a *accounts) serveWebhookStatus(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || r.Method != "GET" || r.URL.Path != "/api/settings/webhook" {
		return false
	}
	if _, ok := a.authorize(w, r, true); !ok {
		return true
	}
	var pending, failed, delivered int64
	channels := []map[string]any{}
	valid := true
	for _, c := range noticeChannels() {
		if c.raw == "" {
			continue
		}
		var p, f, d int64
		err := a.roles.QueryRow(r.Context(), `SELECT count(*) FILTER(WHERE delivered_at IS NULL AND (attempts<5 OR due>now() AND response_code IS NULL)),
 count(*) FILTER(WHERE delivered_at IS NULL AND attempts=5 AND (due<=now() OR response_code IS NOT NULL)),
 count(delivered_at) FROM webhook_events WHERE destination=$1`, c.key()).Scan(&p, &f, &d)
		if err != nil {
			authError(w, 503, "알림 상태 조회 실패")
			return true
		}
		pending += p
		failed += f
		delivered += d
		valid = valid && c.endpoint() != ""
		channels = append(channels, map[string]any{"name": c.name, "valid": c.endpoint() != "", "pending": p, "failed": f, "delivered": d})
	}
	writeJSON(w, 200, map[string]any{"configured": len(channels) > 0, "valid": len(channels) > 0 && valid, "channels": channels, "pending": pending, "failed": failed, "delivered": delivered})
	return true
}
