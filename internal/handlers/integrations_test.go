package handlers

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/tmpl"
	"github.com/adarsh-jaiss/launchpad/web"
	"github.com/pashagolub/pgxmock/v4"
)

func TestIntegrationRoutes(t *testing.T) {
	files, err := fs.Sub(web.TemplateFS, "templates")
	if err != nil {
		t.Fatal(err)
	}
	original := renderer
	t.Cleanup(func() { renderer = original })
	renderer, err = tmpl.New(files, false)
	if err != nil {
		t.Fatal(err)
	}
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	u := &auth.ContextUser{ID: 7, Login: "dev", Connected: map[int64]bool{}}
	m := auth.NewMiddleware(auth.NewSessionStore(db, 3600), make([]byte, 32), make([]byte, 32), true, func(context.Context, int64) (*auth.ContextUser, error) { return u, nil })
	session := httptest.NewRecorder()
	if err = m.SetSessionCookie(session, "opaque", 3600); err != nil {
		t.Fatal(err)
	}
	const origin = "https://app.example"
	mux := http.NewServeMux()
	h := Actions{}
	mux.HandleFunc("GET /integrations", h.Integrations)
	mux.HandleFunc("POST /integrations/cloudflare", auth.SameOrigin(origin, h.Integrations))
	mux.HandleFunc("POST /repos/org/web/cloudflare", RequireCloudflare(h.Connect))
	mux.HandleFunc("POST /repos/org/web/cloudflare/check", RequireCloudflare(h.CheckDeployment))
	mux.HandleFunc("POST /repos/org/web/cloudflare/secrets", RequireCloudflare(h.ManageSecrets))
	mux.HandleFunc("GET /deployments/kit.zip", RequireCloudflare(DownloadKit))
	check := func(method, path, source, body string, code int) *httptest.ResponseRecorder {
		t.Helper()
		db.ExpectQuery("SELECT id").WithArgs("opaque").WillReturnRows(db.NewRows([]string{"id", "user_id", "created_at", "expires_at"}).AddRow("opaque", int64(7), time.Now(), time.Now().Add(time.Hour)))
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(session.Result().Cookies()[0])
		r.Header.Set("Origin", source)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		m.RequireAuth(mux).ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s got %d", path, w.Code)
		}
		return w
	}
	page := check("GET", "/integrations", "", "", 200).Body.String()
	if strings.Contains(page, `name="token"`) || !strings.Contains(page, "Enable Cloudflare") {
		t.Fatal("unrequested credential prompt")
	}
	setup := check("GET", "/integrations?setup=cloudflare", "", "", 200).Body.String()
	if !strings.Contains(setup, `name="token" type="password"`) || strings.Contains(setup, `src="https://`) {
		t.Fatal("credential form missing or includes a remote script")
	}
	check("GET", "/deployments/kit.zip", "", "", 403)
	check("POST", "/repos/org/web/cloudflare", origin, "", 403)
	check("POST", "/repos/org/web/cloudflare/check", origin, "", 403)
	check("POST", "/repos/org/web/cloudflare/secrets", origin, "operation=remove", 403)
	check("POST", "/integrations/cloudflare", "https://other.example", "operation=disable", 403)
	form := url.Values{"operation": {"connect"}, "account": {"invalid"}, "token": {"private-token-never-echo-this"}}
	w := check("POST", "/integrations/cloudflare", origin, form.Encode(), 303)
	if w.Header().Get("Location") != "/integrations?setup=cloudflare&error=account" || strings.Contains(w.Body.String(), "private-token") {
		t.Fatal("verification failure exposed input")
	}
	u.CloudflareAccount = strings.Repeat("b", 32)
	check("GET", "/deployments/kit.zip", "", "", 200)
	if err = db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
