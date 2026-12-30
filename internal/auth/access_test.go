package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAccess(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		bound       bool
		code        int
		denied      bool
	}{
		{"authorized", "active", true, 200, false}, {"unbound", "active", false, 200, true}, {"outsider", "pending", true, 200, true},
		{"removed", "active", true, 404, true}, {"revoked", "active", true, 401, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, err := pgxmock.NewPool()
			if err != nil {
				t.Fatal(err)
			}
			defer mock.Close()
			role := mock.ExpectQuery("SELECT role").WithArgs(int64(4))
			if tc.bound {
				role.WillReturnRows(mock.NewRows([]string{"role"}).AddRow("viewer"))
			} else {
				role.WillReturnError(pgx.ErrNoRows)
			}
			calls := 0
			client := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				calls++
				h := make(http.Header)
				code := 200
				var body string
				switch r.URL.Path {
				case "/user/memberships/orgs/acme":
					body = `{"state":"` + tc.state + `","organization":{"id":1}}`
				case "/user/installations/5/repositories":
					code = tc.code
					if r.URL.Query().Get("page") == "1" {
						h.Set("Link", `<https://api.github.com/user/installations/5/repositories?page=2>; rel="next"`)
						body = `{"repositories":[{"id":12,"owner":{"login":"other","id":9}}]}`
					} else {
						body = `{"repositories":[{"id":10,"name":"web","owner":{"login":"acme","id":1}}]}`
					}
				default:
					t.Fatalf("unexpected endpoint %s", r.URL.Path)
				}
				return &http.Response{Header: h, StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})})
			a := Access{DB: mock, Org: "acme", OrgID: 1, InstallationID: 5, Client: func(context.Context, string) *github.Client { return client }}
			err = a.AuthorizeLogin(t.Context(), 4, "token")
			if tc.denied {
				if !errors.Is(err, ErrDenied) {
					t.Fatalf("expected denial, got %v", err)
				}
				if !tc.bound && calls > 0 {
					t.Error("called GitHub before checking binding")
				}
			} else if err != nil || calls != 3 {
				t.Fatalf("invalid scope %v", err)
			} else if repos, err := a.repositories(t.Context(), "token"); err != nil || len(repos) != 1 || repos[0].ID != 10 {
				t.Fatal("installation included unrelated repositories", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRepositoryAndOrigin(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/{owner}/{name}/track", SameOrigin("https://app.test", RequireRepository(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })))
	user := &ContextUser{Role: "admin", Repositories: []gh.Repo{{Owner: "acme", Name: "web"}}}
	for _, tc := range []struct {
		repo, origin string
		want         int
	}{
		{"acme/web", "https://app.test", 204}, {"acme/private", "https://app.test", 403}, {"other/web", "https://app.test", 403},
		{"acme/web", "https://attacker.test", 403}, {"acme/web", "", 403}, {"acme/web", "null", 403},
	} {
		r := httptest.NewRequest("POST", "/repos/"+tc.repo+"/track", nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userContextKey, user)))
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
}

func TestSessionAccessAndLogout(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewSessionStore(db, 3600)
	m, _ := testMiddleware(t, store, func(ctx context.Context, key string, _ bool) (*ContextUser, error) {
		sess, err := store.Get(ctx, key)
		if err != nil {
			return nil, ErrSession
		}
		return &ContextUser{ID: sess.UserID}, nil
	})
	w := httptest.NewRecorder()
	if err := m.SetSessionCookie(w, "opaque", 3600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/me", nil)
	req.AddCookie(w.Result().Cookies()[0])
	handler := m.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFromContext(r.Context()).ID != 4 {
			t.Error("incorrect actor")
		}
		w.WriteHeader(204)
	}))
	db.ExpectQuery("SELECT id").WithArgs("opaque").WillReturnRows(db.NewRows([]string{"id", "user_id", "created_at", "expires_at"}).AddRow("opaque", int64(4), time.Now(), time.Now().Add(time.Hour)))
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	db.ExpectExec("DELETE FROM sessions").WithArgs("opaque").WillReturnResult(pgxmock.NewResult("DELETE", 1))
	if err = m.Revoke(req); err != nil {
		t.Fatal(err)
	}
	db.ExpectQuery("SELECT id").WithArgs("opaque").WillReturnError(pgx.ErrNoRows)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatalf("removed session got %d", w.Code)
	}
	if err = db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOAuthScopeAcrossOwners(t *testing.T) {
	m, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.ExpectQuery("SELECT role").WithArgs(int64(17)).WillReturnRows(m.NewRows([]string{"role"}).AddRow("admin"))
	c := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/user/repos" || r.Method != "GET" {
			t.Fatalf("unexpected call %v", r.URL)
		}
		header := http.Header{}
		body := `[{"id":3,"name":"web","owner":{"login":"org"},"permissions":{"admin":true,"push":true}}]`
		if r.URL.Query().Get("page") == "1" {
			header.Set("Link", `<https://api.github.com/user/repos?page=2>; rel="next"`)
			body = `[{"id":1,"name":"web","owner":{"login":"dev"}}]`
		}
		return &http.Response{StatusCode: 200, Header: header, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	a := Access{OAuth: true, DB: m, Client: func(context.Context, string) *github.Client { return c }}
	if err := a.AuthorizeLogin(t.Context(), 17, "token"); err != nil {
		t.Fatal(err)
	}
	list, err := a.repositories(t.Context(), "token")
	if err != nil || len(list) != 2 || list[0].Push || !list[1].Push || !list[1].Admin {
		t.Fatal(list, err)
	}
	u := ContextUser{Repositories: list, Connected: map[int64]bool{3: true, 9: true}}
	if got := u.PipelineRepos(); len(got) != 1 || got[0].Owner != "org" {
		t.Fatal(got)
	}
}

func TestResolveSessionScope(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key := make([]byte, 32)
	encrypted, err := EncryptToken("oauth", key)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	a := Access{DB: db, OAuth: true, Client: func(_ context.Context, token string) *github.Client {
		if token != "oauth" {
			t.Fatal("unexpected GitHub credential")
		}
		return github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			calls++
			body := `[{"id":5,"name":"new","full_name":"acme/new","owner":{"login":"acme"}},{"id":7,"name":"old","full_name":"acme/old","owner":{"login":"acme"}}]`
			if calls == 3 {
				body = "[]"
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})
	}}
	for i := range 3 {
		db.ExpectQuery("SELECT u.id,u.login.*FROM sessions.*JOIN role_bindings.*expires_at>now").WithArgs("session").WillReturnRows(
			db.NewRows([]string{"id", "login", "name", "avatar", "token", "role", "ids"}).AddRow(int64(4), "dev", "", "", encrypted, "admin", []int64{5, 6}))
		u, err := a.ResolveSession(t.Context(), "session", key, false)
		if err != nil {
			t.Fatal(err)
		}
		if i < 2 && (len(u.Tracked) != 1 || u.Tracked[0].RepoFullName != "acme/new" || !u.Connected[5] || u.Connected[6] || u.Connected[7]) {
			t.Fatal("incorrect visible repository set")
		}
		if i == 2 && (len(u.Tracked) > 0 || len(u.PipelineRepos()) > 0) {
			t.Fatal("revoked access retained")
		}
	}
	db.ExpectQuery("SELECT u.id").WithArgs("session").WillReturnError(pgx.ErrNoRows)
	if _, err := a.ResolveSession(t.Context(), "session", key, true); !errors.Is(err, ErrSession) || calls != 3 {
		t.Fatal("expired session reached GitHub")
	}
	db.ExpectQuery("SELECT u.id").WithArgs("session").WillReturnRows(
		db.NewRows([]string{"id", "login", "name", "avatar", "token", "role", "ids"}).AddRow(int64(4), "dev", "", "", encrypted, "", []int64{5}))
	if _, err := a.ResolveSession(t.Context(), "session", key, false); !errors.Is(err, ErrDenied) || calls != 3 {
		t.Fatal("missing role must deny before GitHub")
	}
	if err = db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
