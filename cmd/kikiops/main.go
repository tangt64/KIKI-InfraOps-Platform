package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

type client struct {
	endpoint, token, format string
	http                    *http.Client
}

func (c *client) request(ctx context.Context, method, path string, body any) (any, error) {
	base, err := url.Parse(c.endpoint)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, errors.New("invalid server URL")
	}
	if base.Scheme == "http" && (c.token != "" || path == "/api/v1/login") {
		host := base.Hostname()
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, errors.New("authentication requires HTTPS or loopback HTTP")
		}
	}
	var reader io.Reader
	if body != nil {
		data, e := json.Marshal(body)
		if e != nil {
			return nil, e
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.endpoint, "/")+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("X-KIKI-USER-TOKEN", c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, (16<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 16<<20 {
		return nil, errors.New("response exceeds size limit")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(data)))
	}
	var value any
	if err = json.Unmarshal(data, &value); err != nil {
		return nil, fmt.Errorf("invalid API response: %w", err)
	}
	return value, nil
}

func display(w io.Writer, format string, value any, columns []string) error {
	if format == "json" || len(columns) == 0 {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(value)
	}
	var rows []any
	switch x := value.(type) {
	case []any:
		rows = x
	case map[string]any:
		for _, key := range []string{"items", "nodes", "inventories"} {
			if list, ok := x[key].([]any); ok {
				rows = list
				break
			}
		}
		if rows == nil {
			rows = []any{x}
		}
	}
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(t, strings.ToUpper(strings.Join(columns, "\t")))
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			fmt.Fprintln(t, row)
			continue
		}
		vals := make([]string, len(columns))
		for i, k := range columns {
			if v, ok := m[k]; ok && v != nil {
				vals[i] = strings.ReplaceAll(fmt.Sprint(v), "\n", " ")
			} else {
				vals[i] = "-"
			}
		}
		fmt.Fprintln(t, strings.Join(vals, "\t"))
	}
	return t.Flush()
}

func root() *cobra.Command {
	c := &client{endpoint: os.Getenv("KIKI_OPS_URL"), token: os.Getenv("KIKI_OPS_TOKEN"), http: &http.Client{Timeout: 12 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if c.endpoint == "" {
		c.endpoint = "http://127.0.0.1:8090"
	}
	r := &cobra.Command{Use: "kikiops", Short: "KIKI OPS infrastructure automation CLI", SilenceUsage: true, SilenceErrors: true, PersistentPreRunE: func(*cobra.Command, []string) error {
		if c.format != "table" && c.format != "json" {
			return errors.New("output must be table or json")
		}
		return nil
	}}
	r.PersistentFlags().StringVar(&c.endpoint, "server", c.endpoint, "KIKI OPS server URL (KIKI_OPS_URL)")
	r.PersistentFlags().StringVarP(&c.format, "output", "o", "table", "table or json")
	invoke := func(cmd *cobra.Command, method, path string, body any, cols []string) error {
		x, e := c.request(cmd.Context(), method, path, body)
		if e != nil {
			return e
		}
		return display(cmd.OutOrStdout(), c.format, x, cols)
	}
	group := func(name, description string) *cobra.Command {
		g := &cobra.Command{Use: name, Short: description}
		r.AddCommand(g)
		return g
	}
	add := func(parent *cobra.Command, use, desc, method, path string, n int, cols []string) {
		parent.AddCommand(&cobra.Command{Use: use, Short: desc, Args: cobra.ExactArgs(n), RunE: func(cmd *cobra.Command, args []string) error {
			p := path
			if n == 1 {
				p = strings.ReplaceAll(p, "{id}", url.PathEscape(args[0]))
			}
			var body any
			if method == "POST" {
				body = map[string]any{}
			}
			return invoke(cmd, method, p, body, cols)
		}})
	}
	add(r, "health", "Check database readiness", "GET", "/health/ready", 0, []string{"status", "database"})
	r.AddCommand(projectCommand(c))
	add(r, "workflows", "List saved workflows", "GET", "/api/workflows", 0, nil)
	add(r, "peers", "Show reporting remote runners", "GET", "/api/runners/peers", 0, nil)
	runners := group("runners", "Local runner management")
	add(runners, "list", "List runners", "GET", "/api/runners", 0, []string{"name", "status", "running", "capacity"})
	add(runners, "queue", "List queue", "GET", "/api/runners/queue", 0, []string{"job_id", "operation", "runner", "state"})
	nodes := group("nodes", "Inspect managed nodes")
	add(nodes, "list", "List nodes", "GET", "/api/nodes", 0, []string{"node_id", "hostname", "address", "health_status"})
	add(nodes, "get ID", "Inspect node", "GET", "/api/nodes/{id}", 1, nil)
	ssh := &cobra.Command{Use: "ssh-test ID", Short: "Test controller SSH key", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return invoke(cmd, "POST", "/api/nodes/"+url.PathEscape(args[0])+"/ssh/test", map[string]any{"auth_mode": "controller_key"}, []string{"node_id", "ok", "message"})
	}}
	nodes.AddCommand(ssh)
	var hours, lines int
	collect := &cobra.Command{Use: "collect ID", Short: "Collect system journal from one node", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return invoke(cmd, "POST", "/api/nodes/"+url.PathEscape(args[0])+"/ssh/collect", map[string]any{"auth_mode": "controller_key", "hours": hours, "lines": lines}, []string{"job_id", "line_count", "ok"})
	}}
	collect.Flags().IntVar(&hours, "hours", 1, "Lookback hours")
	collect.Flags().IntVar(&lines, "lines", 20, "Maximum lines")
	nodes.AddCommand(collect)
	inv := group("inventories", "Inspect inventories")
	add(inv, "list", "List inventories", "GET", "/api/settings/inventories", 0, []string{"inventory"})
	add(inv, "get NAME", "Inspect inventory", "GET", "/api/settings/inventories/{id}", 1, nil)
	jobs := group("jobs", "Create and operate Ansible jobs")
	jobCols := []string{"job_id", "title", "group_name", "status"}
	add(jobs, "list", "List jobs", "GET", "/api/jobs", 0, jobCols)
	add(jobs, "get ID", "Show job and YAML", "GET", "/api/jobs/{id}", 1, nil)
	add(jobs, "logs ID", "Show job log evidence", "GET", "/api/jobs/{id}/logs/analysis", 1, nil)
	var title, inventory, target, prompt, mode string
	gen := &cobra.Command{Use: "generate", Short: "Generate and prevalidate playbook", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		return invoke(cmd, "POST", "/api/jobs", map[string]any{"title": title, "inventory": inventory, "group_name": target, "prompt": prompt, "output_mode": mode, "constraints": []string{}}, jobCols)
	}}
	gen.Flags().StringVar(&title, "title", "", "Job title")
	gen.Flags().StringVar(&inventory, "inventory", "", "Inventory name")
	gen.Flags().StringVar(&target, "group", "", "Target group")
	gen.Flags().StringVar(&prompt, "prompt", "", "Automation request")
	gen.Flags().StringVar(&mode, "mode", "playbook", "playbook, role or auto")
	for _, name := range []string{"title", "inventory", "group", "prompt"} {
		_ = gen.MarkFlagRequired(name)
	}
	jobs.AddCommand(gen)
	for _, op := range []string{"validate", "dryrun", "approve", "run"} {
		op := op
		name := op
		if op == "dryrun" {
			name = "dry-run"
		}
		var yes bool
		cmd := &cobra.Command{Use: name + " ID", Short: op + " job", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			if (op == "approve" || op == "run") && !yes {
				return errors.New("explicit --yes is required")
			}
			x, e := c.request(cmd.Context(), "POST", "/api/jobs/"+url.PathEscape(args[0])+"/"+op, map[string]any{})
			if e != nil {
				return e
			}
			if e = display(cmd.OutOrStdout(), c.format, x, jobCols); e != nil {
				return e
			}
			m, _ := x.(map[string]any)
			want := map[string]string{"validate": "VALIDATED", "dryrun": "DRYRUN_OK", "approve": "APPROVED", "run": "SUCCESS"}
			if m["status"] != want[op] {
				return fmt.Errorf("job did not reach %s", want[op])
			}
			return nil
		}}
		if op == "approve" || op == "run" {
			cmd.Flags().BoolVar(&yes, "yes", false, "Explicitly confirm this action")
		}
		jobs.AddCommand(cmd)
	}
	k8s := group("k8s", "Kubernetes diagnostics")
	add(k8s, "list", "List registered clusters", "GET", "/api/v1/k8s/clusters", 0, []string{"name", "context", "namespace"})
	var question string
	diag := &cobra.Command{Use: "diagnose CLUSTER", Short: "Read-only Kubernetes AI diagnosis", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		x, err := c.request(cmd.Context(), "POST", "/api/v1/k8s/analyze", map[string]any{"cluster_name": args[0], "prompt": question, "include_snapshot": true})
		if err != nil {
			return err
		}
		result, _ := x.(map[string]any)
		snapshot, _ := result["snapshot"].(map[string]any)
		checks, _ := snapshot["checks"].([]any)
		rows := []any{}
		failed := len(checks) == 0 || result["analysis_error"] != ""
		for _, check := range checks {
			item, _ := check.(map[string]any)
			outcome, _ := item["result"].(map[string]any)
			ok := outcome["ok"] == true
			rows = append(rows, map[string]any{"check": item["name"], "ok": ok})
			failed = failed || !ok
		}
		if c.format == "json" {
			err = display(cmd.OutOrStdout(), c.format, x, nil)
		} else {
			err = display(cmd.OutOrStdout(), c.format, rows, []string{"check", "ok"})
			if err == nil {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "\nDiagnosis:", result["analysis"])
			}
		}
		if err != nil {
			return err
		}
		if failed {
			return errors.New("one or more Kubernetes checks or AI diagnosis failed")
		}
		return nil
	}}
	diag.Flags().StringVar(&question, "prompt", "현재 상태와 근거를 한국어로 진단해 주세요.", "Diagnostic question")
	k8s.AddCommand(diag)
	llm := group("llm", "Language model operations")
	add(llm, "status", "Check model", "GET", "/api/prompt/status", 0, []string{"model", "connected", "message"})
	llm.AddCommand(&cobra.Command{Use: "ask QUESTION", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return invoke(cmd, "POST", "/api/prompt/run", map[string]any{"prompt": args[0]}, []string{"content"})
	}})
	auth := group("auth", "Session operations")
	auth.AddCommand(&cobra.Command{Use: "login USER", Short: "Read password from stdin and print session token", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		p, e := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 4097))
		if e != nil {
			return e
		}
		if len(p) > 4096 || len(bytes.TrimSpace(p)) == 0 {
			return errors.New("provide password on stdin")
		}
		x, e := c.request(cmd.Context(), "POST", "/api/v1/login", map[string]string{"username": args[0], "password": strings.TrimRight(string(p), "\r\n")})
		if e != nil {
			return e
		}
		m, _ := x.(map[string]any)
		token, ok := m["access_token"].(string)
		if !ok || token == "" {
			return errors.New("missing session token")
		}
		fmt.Fprintln(cmd.OutOrStdout(), token)
		return nil
	}})
	add(auth, "logout", "Revoke KIKI_OPS_TOKEN", "POST", "/api/v1/logout", 0, nil)
	return r
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := root().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
