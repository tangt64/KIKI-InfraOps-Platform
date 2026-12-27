package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func setting(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func database(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	if strings.HasPrefix(dsn, "sqlite:///") || strings.HasPrefix(dsn, "sqlite+pysqlite:///") {
		// SQLite belongs to FastAPI, including its in-memory development database.
		return nil, nil
	}
	dsn = strings.Replace(dsn, "postgresql+psycopg2://", "postgresql://", 1)
	if !strings.HasPrefix(dsn, "postgresql://") && !strings.HasPrefix(dsn, "postgres://") {
		return nil, errors.New("DATABASE_URL must specify PostgreSQL or SQLite")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL configuration")
	}
	config.MaxConns = 4
	config.ConnConfig.ConnectTimeout = 3 * time.Second
	return pgxpool.NewWithConfig(ctx, config)
}

func handler(target *url.URL, pool *pgxpool.Pool) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = r.In.Host
			r.SetXForwarded()
			// Preserve repeated parameters and the original query encoding.
			r.Out.URL.RawQuery = r.In.URL.RawQuery
		},
		FlushInterval: -1,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/health/go" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"status":"ok","service":"kiki-ops-go"}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/health/ready" {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if pool != nil && pool.Ping(ctx) != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				w.Write([]byte(`{"status":"not_ready","database":"unavailable"}`))
				return
			}
			// Keep Alembic schema checks and the existing readiness response.
			r = r.WithContext(ctx)
		}
		proxy.ServeHTTP(w, r)
	})
}

func run() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot read .env")
	}
	addr := setting("KIKI_GO_ADDR", "127.0.0.1:8090")
	standalone := enabled("KIKI_GO_STANDALONE", "true")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := database(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	if pool != nil {
		defer pool.Close()
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		return migrateNative(ctx, pool)
	}
	if len(os.Args) > 1 && os.Args[1] == "monitor" {
		return runMonitor(ctx, pool, len(os.Args) > 2 && os.Args[2] == "--once")
	}
	if len(os.Args) > 1 && os.Args[1] == "scheduler" {
		return runScheduler(ctx, pool, len(os.Args) > 2 && os.Args[2] == "--once")
	}
	if len(os.Args) > 1 && os.Args[1] == "collections" {
		return runCollections(ctx, pool, len(os.Args) > 2 && os.Args[2] == "--once")
	}
	if standalone && pool == nil {
		return errors.New("standalone mode requires PostgreSQL")
	}
	auth, err := openAccounts(pool)
	if err != nil {
		return errors.New("cannot open account store")
	}
	defer auth.db.Close()
	if len(os.Args) > 1 && os.Args[1] == "init-admin" {
		return auth.bootstrapAdmin(os.Stdin)
	}
	var fallback http.Handler = http.NotFoundHandler()
	if !standalone {
		target, err := url.Parse(setting("KIKI_FASTAPI_URL", "http://127.0.0.1:"+setting("APP_PORT", "8000")))
		if err != nil || target.Hostname() == "" || (target.Scheme != "http" && target.Scheme != "https") ||
			target.User != nil || target.RawQuery != "" || target.Fragment != "" || (target.Path != "" && target.Path != "/") || target.Host == addr {
			return errors.New("KIKI_FASTAPI_URL must be a separate HTTP(S) origin")
		}

		fallback = handler(target, pool)
	}
	server := &http.Server{Addr: addr, Handler: auth.nativeHandler(fallback), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	done := make(chan error, 1)
	if standalone && pool != nil {
		workerCtx, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() { defer close(stopped); auth.runGitSync(workerCtx) }()
		defer func() { cancel(); <-stopped }()
	}
	for _, channel := range noticeChannels() {
		if pool == nil || channel.endpoint() == "" {
			continue
		}
		notifyCtx, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() { defer close(stopped); channel.run(notifyCtx, pool) }()
		defer func() { cancel(); <-stopped }()
	}
	if standalone && enabled("KIKI_EMBEDDED_SCHEDULER", "true") {
		workerCtx, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() { defer close(stopped); _ = runScheduler(workerCtx, pool, false) }()
		defer func() { cancel(); <-stopped }()
	}
	if standalone && pool != nil && os.Getenv("KIKI_RUNNER_ROUTES") != "" {
		go auth.restoreExecutions(ctx)
	}
	go func() { done <- server.ListenAndServe() }()
	log.Printf("KIKI OPS Go listening on %s", addr)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func (a *accounts) nativeHandler(fallback http.Handler) http.Handler {
	routes := []func(http.ResponseWriter, *http.Request) bool{
		a.serveHealth,
		a.serve,
		a.serveRoles,
		a.serveTeamSettings,
		a.serveSettings,
		a.serveInventory,
		a.serveSSH,
		a.serveNodes,
		a.serveNodeRemoval,
		a.serveNodeAnalysis,
		a.serveBuilder,
		a.serveDraftRevisions,
		a.serveGitProjects,
		a.serveGitPush,
		a.serveBuilderCatalog,
		a.serveBuilderGalaxy,
		a.serveGeneration,
		a.serveRAG,
		a.serveRemediation,
		a.serveArtifacts,
		a.serveJobCollection,
		a.serveRunners,
		a.serveRunnerPeers,
		a.serveExecutionLog,
		a.serveJobs,
		a.serveTerminal,
		a.serveMonitoring,
		a.serveCollections,
		a.servePrompt,
		a.serveTemplates,
		a.serveWorkflows,
		a.serveTemplateEvent,
		a.serveSchedules,
		a.serveWebhookStatus,
		a.serveAudit,
		a.serveAgents,
		a.serveAutonomy,
		a.serveRecovery,
		a.serveIntent,
		a.serveCLIGeneration,
		a.serveCLIRole,
		a.serveCLIRun,
		a.serveConsole,
		a.serveRegistry,
		a.serveConsoleInventory,
		a.serveCloudDiagnostic,
		a.serveExternalAIOps,
		a.serveLogOps,
		a.serveActivity,
		a.servePageForms,
		a.servePages,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, route := range routes {
			if route(w, r) {
				return
			}
		}
		fallback.ServeHTTP(w, r)
	})
}
