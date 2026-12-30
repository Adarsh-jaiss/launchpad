package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/config"
	"github.com/adarsh-jaiss/launchpad/internal/database"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
)

func TestReadinessHeaders(t *testing.T) {
	for input, want := range map[string]string{"sg": "SG", "IN": "IN", "NL": "NL", "": "", "SGP": "", "S1": "", "SG\nextra": ""} {
		t.Setenv("CLOUDFLARE_COUNTRY_A2", input)
		h := http.Header{}
		readinessHeaders(h, 12500*time.Microsecond)
		if h.Get("X-Launchpad-Country") != want || h.Get("Server-Timing") != "db;dur=12.50" || h.Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected readiness headers %v", h)
		}
	}
}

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
		"/rollbacks":              "Database plan", "/rollbacks?repo=102": "Database apply",
		"/integrations": "Enable Cloudflare", "/activity": "repository.connect",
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
		{"GET", "/integrations", 303}, {"GET", "/rollbacks", 303}, {"POST", "/integrations/cloudflare", 303},
		{"GET", "/repos/a/b/actions", 303}, {"POST", "/repos/a/b/dispatch", 404},
	} {
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.want {
			t.Errorf("%s got %d", tc.path, w.Code)
		}
	}
}

// Exercise the actual OAuth router with the public HTTPS origin and no GitHub
// token, external identity exchange or live database.
func TestCustomDomainLogin(t *testing.T) {
	if err := templates(false); err != nil {
		t.Fatal(err)
	}
	const origin = "https://launchpad.sixteenlabs.space"
	cfg := &config.Config{BaseURL: origin, GitHubClientID: "fixture", GitHubClientSecret: "fixture-private-key", SessionSecret: make([]byte, 32), EncryptionKey: make([]byte, 32)}
	router := liveRouter(t.Context(), cfg, &database.DB{}, monitor.Store{OAuth: true}, nil)
	for _, path := range []string{"/healthz", "/login", "/login?retry=1", "/static/js/app.js", "/static/favicon.svg"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", origin+path, nil))
		if w.Code != 200 || w.Body.Len() == 0 || strings.Contains(w.Body.String(), cfg.GitHubClientSecret) {
			t.Errorf("%s invalid public response: %d", path, w.Code)
		}
		if path == "/login" && (!strings.Contains(w.Body.String(), "Continue with GitHub") || !strings.Contains(w.Body.String(), "</html>")) {
			t.Fatal("login template failed")
		}
		if path == "/login?retry=1" && (!strings.Contains(w.Body.String(), "Try again with GitHub") ||
			!strings.Contains(w.Body.String(), `href="/auth/github"`) || !strings.Contains(w.Body.String(), "five minutes")) {
			t.Fatal("retry page missing sign-in guidance")
		}
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", origin+"/auth/github", nil))
	location, err := w.Result().Location()
	if err != nil || w.Code != 307 || location.Host != "github.com" || location.Path != "/login/oauth/authorize" || location.Query().Get("redirect_uri") != origin+"/auth/github/callback" || location.Query().Get("code_challenge_method") != "S256" || strings.Contains(location.String(), cfg.GitHubClientSecret) {
		t.Fatal("invalid hosted OAuth redirect")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "oauth_state" || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Domain != "" {
		t.Fatal("host-only OAuth cookie protection missing")
	}
	for _, tc := range []struct {
		origin string
		status int
	}{
		{origin, 303}, {"https://other.sixteenlabs.space", 403}, {"https://launchpad-sixteenlabs.example.workers.dev", 403}, {"", 403},
	} {
		r := httptest.NewRequest("POST", origin+"/auth/logout", nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("origin %q, status %d", tc.origin, w.Code)
		}
	}
}

func TestPreviewCloudflareOptIn(t *testing.T) {
	if err := templates(false); err != nil {
		t.Fatal(err)
	}
	router := previewRouter()
	var cookie *http.Cookie
	request := func(path, form string, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if form != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(form))
		if form != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d expected %d", path, w.Code, status)
		}
		return w
	}
	for _, path := range []string{"/dashboard", "/repos/acme-corp/frontend", "/services/1", "/rollbacks", "/pipelines"} {
		page := request(path, "", 200).Body.String()
		if strings.Contains(page, `href="/deployments`) || strings.Contains(page, "Cloudflare") {
			t.Fatal("Cloudflare visible by default at", path)
		}
	}
	request("/deployments/kit.zip", "", 403)
	request("/rollbacks?repo=999", "", 403)
	if got := request("/deployments", "", 303).Header().Get("Location"); got != "/integrations?setup=cloudflare" {
		t.Fatal(got)
	}
	if strings.Contains(request("/integrations?setup=cloudflare", "", 200).Body.String(), `name="token"`) {
		t.Fatal("demo requests real credentials")
	}
	cookie = request("/integrations/cloudflare", "operation=connect", 303).Result().Cookies()[0]
	request("/deployments/kit.zip", "", 200)
	if !strings.Contains(request("/deployments", "", 200).Body.String(), "Cloudflare Containers") {
		t.Fatal("missing sample connection")
	}
	cookie = request("/integrations/cloudflare", "operation=disable", 303).Result().Cookies()[0]
	request("/deployments/kit.zip", "", 403)
	request("/deployments", "", 303)
}
