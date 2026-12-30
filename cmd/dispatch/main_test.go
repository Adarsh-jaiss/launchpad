package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adarsh-jaiss/launchpad/internal/config"
	"github.com/adarsh-jaiss/launchpad/internal/database"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
)

func TestPreview(t *testing.T) {
	if err := templates(false); err != nil {
		t.Fatal(err)
	}
	router := previewRouter()
	for path, want := range map[string]string{
		"/dashboard": "Pipeline activity", "/dashboard?days=30": "chart-column",
		"/services": "Customer portal", "/services?archived=1": "Legacy gateway",
		"/services/1": "web-production", "/services/2": "api-staging", "/services/new?repo=102": "Register service",
		"/pipelines?service_id=2": "deploy: staging release",
		"/deployments":            "Cloudflare Containers", "/activity": "repository.connect",
		"/pipelines":                   "jobs?attempt=1",
		"/repos":                       "api-gateway",
		"/repos/acme-corp/api-gateway": "/runs",
		"/repos/acme-corp/api-gateway/runs/9001/jobs?attempt=1": "Logs",
		"/repos/acme-corp/api-gateway/jobs/8001/log":            "Find next",
		"/static/js/app.js": "EventSource",
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), "/environments") {
			t.Errorf("%s: got %d, expected %q without environment links", path, w.Code, want)
		}
	}
}

func TestLiveBoundary(t *testing.T) {
	if err := templates(false); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{BaseURL: "https://deploy.example", GitHubClientID: "app", SessionSecret: make([]byte, 32), EncryptionKey: make([]byte, 32)}
	router := liveRouter(t.Context(), cfg, &database.DB{}, monitor.Store{}, []byte("secret"))
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/healthz", 200}, {"GET", "/api/v1/me", 401}, {"GET", "/api/v1/pipelines", 401}, {"GET", "/api/v1/events", 401},
		{"POST", "/auth/logout", 403}, {"POST", "/api/v1/admin/users/5/revoke-sessions", 401},
		{"GET", "/repos/org/repo/jobs/45/log", 303}, {"POST", "/api/v1/webhooks/github", 401},
		{"POST", "/repos/org/repo/dispatch", 404}, {"GET", "/repos/org/repo/environments/prod/export", 404},
		{"POST", "/repos/org/repo/environments/prod/secrets", 404}, {"GET", "/repos/org/repo/environments/prod/advanced", 404},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.want {
			t.Errorf("%s %s status %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/auth/github", nil))
	redirect, err := w.Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	q := redirect.Query()
	if q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Has("scope") {
		t.Error("unsafe OAuth authorization request")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].MaxAge != 300 {
		t.Error("unsafe OAuth cookie")
	}
}

func TestOAuthRouter(t *testing.T) {
	cfg := &config.Config{BaseURL: "https://lp.example", GitHubClientID: "test", SessionSecret: make([]byte, 32), EncryptionKey: make([]byte, 32)}
	router := liveRouter(t.Context(), cfg, &database.DB{}, monitor.Store{OAuth: true}, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/auth/github", nil))
	location, err := w.Result().Location()
	if err != nil || location.Query().Get("scope") != "repo" || location.Query().Get("code_challenge_method") != "S256" {
		t.Fatal("invalid OAuth request")
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/api/v1/webhooks/github", 404}, {"POST", "/api/v1/repos/a/b/actions/1", 401},
		{"POST", "/api/v1/repos/a/b/actions/1/policy", 401}, {"GET", "/api/v1/repos/a/b/requests/1", 401},
		{"POST", "/repos/a/b/cloudflare/check", 303}, {"GET", "/services", 303}, {"GET", "/services/1", 303}, {"GET", "/services/new", 303}, {"POST", "/repos/a/b/services", 303},
		{"GET", "/repos/a/b/actions", 303}, {"POST", "/repos/a/b/dispatch", 404},
	} {
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.want {
			t.Errorf("%s got %d", tc.path, w.Code)
		}
	}
}
