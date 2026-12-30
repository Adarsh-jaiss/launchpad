package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/config"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	"github.com/adarsh-jaiss/launchpad/internal/database"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/handlers"
	"github.com/adarsh-jaiss/launchpad/internal/models"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
	"github.com/adarsh-jaiss/launchpad/internal/tmpl"
	"github.com/adarsh-jaiss/launchpad/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	setupLogging(cfg.LogLevel)

	if err := templates(cfg.DevPreview); err != nil {
		return err
	}
	if cfg.DevPreview {
		slog.Warn("local preview with mock data only")
		return serve(ctx, fmt.Sprintf("127.0.0.1:%d", cfg.Port), previewRouter())
	}
	integration, err := cfg.LoadIntegration()
	if err != nil {
		return err
	}
	connect, cancelConnect := context.WithTimeout(ctx, 10*time.Second)
	db, err := database.New(connect, cfg.DatabaseURL)
	cancelConnect()
	if err != nil {
		return fmt.Errorf("cannot connect to the configured database")
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	store := monitor.Store{OAuth: integration.OAuth, DB: db.Pool, Org: integration.Organization, OrgID: integration.OrganizationID, InstallationID: integration.InstallationID}
	if err := store.Bind(ctx); err != nil {
		return fmt.Errorf("bind installation: %w", err)
	}
	app := &gh.Installation{ClientID: cfg.GitHubClientID, Org: store.Org, ID: store.InstallationID, OrgID: store.OrgID, Key: integration.PrivateKey, Client: gh.NewClient}
	workers, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	if store.OAuth {
		wg.Go(func() { control.Service{DB: db.Pool, Key: cfg.EncryptionKey, Client: gh.NewClient}.Work(workers) })
		wg.Go(func() { store.PollOAuth(workers, cfg.EncryptionKey, integration.BackfillDays) })
	} else {
		wg.Go(func() { store.Work(workers) })
		wg.Go(func() { store.Reconcile(workers, app, integration.BackfillDays) })
	}
	defer func() { cancel(); wg.Wait() }()
	return serve(ctx, fmt.Sprintf(":%d", cfg.Port), liveRouter(ctx, cfg, db, store, integration.WebhookSecret))
}

func templates(preview bool) error {
	templates, err := fs.Sub(web.TemplateFS, "templates")
	if err != nil {
		return err
	}
	renderer, err := tmpl.New(templates, preview)
	if err != nil {
		return err
	}
	handlers.SetRenderer(renderer)
	return nil
}

func baseRouter() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServer(http.FS(web.StaticFS)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/dashboard", http.StatusSeeOther) })
	return mux
}

func readinessHeaders(h http.Header, elapsed time.Duration) {
	h.Set("Cache-Control", "no-store")
	h.Set("Server-Timing", fmt.Sprintf("db;dur=%.2f", elapsed.Seconds()*1000))
	// Only the container runtime knows the country. Request headers describe the client or edge.
	country := strings.ToUpper(os.Getenv("CLOUDFLARE_COUNTRY_A2"))
	if len(country) == 2 && country[0] >= 'A' && country[0] <= 'Z' && country[1] >= 'A' && country[1] <= 'Z' {
		h.Set("X-Launchpad-Country", country)
	}
}

func liveRouter(ctx context.Context, cfg *config.Config, db *database.DB, store monitor.Store, secret []byte) http.Handler {
	mux := baseRouter()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		start := time.Now()
		if err := db.Ready(ctx); err != nil {
			http.Error(w, "not ready", 503)
			return
		}
		readinessHeaders(w.Header(), time.Since(start))
		fmt.Fprintln(w, "ok")
	})
	if !store.OAuth {
		mux.HandleFunc("POST /api/v1/webhooks/github", store.Webhook(secret))
	}

	users := models.NewUserStore(db.Pool)
	sessions := auth.NewSessionStore(db.Pool, cfg.SessionMaxAge)
	tracked := models.NewTrackedRepoStore(db.Pool)
	access := auth.Access{OAuth: store.OAuth, DB: db.Pool, Org: store.Org, OrgID: store.OrgID, InstallationID: store.InstallationID, Client: gh.NewClient}
	resolve := func(ctx context.Context, id int64) (*auth.ContextUser, error) {
		return access.ResolveUser(ctx, id, cfg.EncryptionKey)
	}
	secure := strings.HasPrefix(cfg.BaseURL, "https://")
	middleware := auth.NewMiddleware(sessions, cfg.SessionSecret, cfg.EncryptionKey, secure, resolve)
	oauth := auth.NewOAuthConfig(cfg.GitHubClientID, cfg.GitHubClientSecret, cfg.BaseURL)
	if store.OAuth {
		oauth.Scopes = []string{"repo"}
	}
	login := handlers.NewAuthHandler(oauth, sessions, users, middleware, cfg.EncryptionKey, secure, access)
	mux.HandleFunc("GET /login", login.LoginPage)
	mux.HandleFunc("GET /auth/github", login.BeginOAuth)
	mux.HandleFunc("GET /auth/github/callback", login.Callback)
	mux.HandleFunc("POST /auth/logout", auth.SameOrigin(cfg.BaseURL, login.Logout))

	protect := func(pattern string, h http.HandlerFunc) {
		if !strings.HasPrefix(pattern, "GET ") {
			h = auth.SameOrigin(cfg.BaseURL, h)
		}
		mux.Handle(pattern, middleware.RequireAuth(h))
	}
	protect("GET /api/v1/me", handlers.Me)
	protect("POST /api/v1/admin/users/{id}/revoke-sessions", login.RevokeSessions)

	repos := handlers.NewReposHandler(tracked)
	workflows := handlers.NewWorkflowsHandler()
	obs := handlers.NewObservabilityHandler()
	pipelines := handlers.Pipelines{Store: store, Stopping: ctx.Done()}
	protect("GET /pipelines", pipelines.Page)
	protect("GET /api/v1/pipelines", pipelines.List)
	protect("GET /api/v1/events", pipelines.Events)
	protect("GET /dashboard", pipelines.Dashboard)
	protect("GET /activity", pipelines.Activity)
	protect("GET /api/v1/repositories", repos.List)
	protect("GET /api/v1/repositories/{id}", repos.Detail)
	protect("GET /repos", repos.ReposPage)
	protect("GET /repos/search", repos.ReposPage)
	protect("GET /sidebar/repos", repos.SidebarRepos)
	// Only these scoped paths may reach a repository. No legacy environment or dispatch routes.
	protect("GET /repos/{owner}/{name}", auth.RequireRepository(repos.RepoDetail))
	protect("POST /repos/{owner}/{name}/track", auth.RequireRepository(repos.TrackRepo))
	protect("DELETE /repos/{owner}/{name}/track", auth.RequireRepository(repos.UntrackRepo))
	connected := func(next http.HandlerFunc) http.HandlerFunc {
		return auth.RequireRepository(func(w http.ResponseWriter, r *http.Request) {
			user := auth.UserFromContext(r.Context())
			if store.OAuth && !user.Connected[auth.Repository(r.Context()).ID] {
				http.Error(w, "connect this repository first", 403)
				return
			}
			next(w, r)
		})
	}
	if store.OAuth {
		h := handlers.Actions{Service: control.Service{DB: db.Pool, Key: cfg.EncryptionKey, Client: gh.NewClient}}
		protect("POST /repos/connect", repos.ConnectSelected)
		protect("GET /services", pipelines.Services)
		protect("GET /services/new", pipelines.NewService)
		protect("GET /services/{id}", pipelines.Services)
		protect("POST /repos/{owner}/{name}/services", connected(pipelines.SaveService))
		protect("GET /rollbacks", h.Rollbacks)
		protect("GET /integrations", h.Integrations)
		protect("POST /integrations/cloudflare", h.Integrations)
		protect("GET /deployments", handlers.RequireCloudflare(h.Deployments))
		protect("GET /deployments/kit.zip", handlers.RequireCloudflare(handlers.DownloadKit))
		protect("POST /repos/{owner}/{name}/cloudflare", handlers.RequireCloudflare(connected(h.Connect)))
		protect("POST /repos/{owner}/{name}/cloudflare/authorize", handlers.RequireCloudflare(connected(login.BeginWorkflowGrant)))
		protect("POST /repos/{owner}/{name}/cloudflare/secrets", handlers.RequireCloudflare(connected(h.ManageSecrets)))
		protect("POST /repos/{owner}/{name}/cloudflare/check", handlers.RequireCloudflare(connected(h.CheckDeployment)))
		protect("GET /repos/{owner}/{name}/actions", connected(h.Page))
		protect("POST /api/v1/repos/{owner}/{name}/actions/{workflow}/policy", connected(h.Mutate))
		protect("POST /api/v1/repos/{owner}/{name}/actions/{workflow}", connected(h.Mutate))
		protect("GET /api/v1/repos/{owner}/{name}/requests/{request}", connected(h.Status))
	}
	protect("GET /repos/{owner}/{name}/runs", connected(workflows.ListWorkflowRuns))
	protect("GET /repos/{owner}/{name}/runs/{runID}/jobs", connected(workflows.GetRunJobs))
	protect("GET /repos/{owner}/{name}/jobs/{jobID}/log", connected(workflows.GetJobLog))
	protect("GET /repos/{owner}/{name}/observability", connected(obs.RepoObservabilityPage))
	protect("GET /repos/{owner}/{name}/observability/history", connected(obs.ObservabilityHistory))
	return mux
}

func previewRouter() http.Handler {
	mux := baseRouter()
	preview := &handlers.DevPreviewHandler{}
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/repos", 303) })
	mux.HandleFunc("POST /auth/logout", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/repos", 303) })
	protect := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, auth.DevPreviewAuth(h)) }
	protect("GET /pipelines", preview.Pipelines)
	protect("GET /dashboard", preview.Dashboard)
	protect("GET /activity", handlers.Pipelines{}.Activity)
	protect("GET /services", handlers.Pipelines{}.Services)
	protect("GET /services/new", handlers.Pipelines{}.NewService)
	protect("GET /services/{id}", handlers.Pipelines{}.Services)
	protect("GET /rollbacks", handlers.Actions{}.Rollbacks)
	protect("GET /integrations", handlers.Actions{}.Integrations)
	protect("POST /integrations/cloudflare", handlers.Actions{}.Integrations)
	protect("GET /deployments", handlers.RequireCloudflare(handlers.Actions{}.Deployments))
	protect("GET /deployments/kit.zip", handlers.RequireCloudflare(handlers.DownloadKit))

	protect("GET /repos", preview.ReposPage)
	protect("GET /repos/search", preview.ReposPage)
	protect("GET /repos/{owner}/{name}", preview.RepoDetail)
	protect("GET /repos/{owner}/{name}/actions", preview.Actions)
	protect("POST /repos/{owner}/{name}/track", preview.TrackRepo)
	protect("DELETE /repos/{owner}/{name}/track", preview.UntrackRepo)
	protect("GET /sidebar/repos", preview.SidebarRepos)

	protect("GET /repos/{owner}/{name}/runs", preview.ListWorkflowRuns)
	protect("GET /repos/{owner}/{name}/runs/{runID}/jobs", preview.GetRunJobs)
	protect("GET /repos/{owner}/{name}/jobs/{jobID}/log", preview.GetJobLog)

	protect("GET /repos/{owner}/{name}/observability", preview.RepoObservability)
	protect("GET /repos/{owner}/{name}/observability/history", preview.ObservabilityHistory)

	return mux
}

func serve(ctx context.Context, addr string, handler http.Handler) error {
	srv := &http.Server{
		Addr: addr, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/static/") {
				w.Header().Set("Cache-Control", "public, max-age=120")
			} else {
				w.Header().Set("Cache-Control", "no-store")
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "same-origin")
			handler.ServeHTTP(w, r)
		}),
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	slog.Info("server starting", "addr", addr)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := srv.Shutdown(drain); err != nil {
			_ = srv.Close()
			return err
		}
		return nil
	}
}

func setupLogging(level string) {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})))
}
