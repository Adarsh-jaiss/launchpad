package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v60/github"
	"github.com/pashagolub/pgxmock/v4"
)

func workspaceResponse(req *http.Request, code int, body string) *http.Response {
	return &http.Response{Request: req, Header: http.Header{}, StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

func TestConnectedSessionRechecksGitHub(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	key := make([]byte, 32)
	encrypted, err := EncryptToken("actor-token", key)
	if err != nil {
		t.Fatal(err)
	}
	var calls, lists atomic.Int32
	status := 200
	canWrite := true
	c := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch r.URL.Path {
		case "/repositories/42":
			return workspaceResponse(r, status, fmt.Sprintf(`{"id":42,"owner":{"login":"org"},"name":"renamed","full_name":"org/renamed","permissions":{"push":%t,"pull":true}}`, canWrite)), nil
		case "/user/repos":
			lists.Add(1)
			return workspaceResponse(r, 200, `[{"id":13,"name":"elsewhere","owner":{"login":"other"}}]`), nil
		case "/user":
			return workspaceResponse(r, 200, `{"id":7}`), nil
		default:
			t.Errorf("unexpected URL %s", r.URL.Path)
			return workspaceResponse(r, 500, "{}"), nil
		}
	})})
	a := Access{OAuth: true, DB: mock, Client: func(_ context.Context, token string) *github.Client {
		if token != "actor-token" {
			t.Fatal("wrong actor")
		}
		return c
	}}
	read := func(connected bool, ids ...int64) (*ContextUser, error) {
		mock.ExpectQuery("SELECT u.id.*FROM sessions.*expires_at>now").WithArgs("session").
			WillReturnRows(mock.NewRows([]string{"id", "login", "name", "avatar", "token", "role", "ids"}).
				AddRow(int64(7), "dev", "", "", encrypted, "admin", ids))
		return a.ResolveSession(t.Context(), "session", key, connected)
	}
	u, err := read(true, 42)
	if err != nil || calls.Load() != 1 || lists.Load() != 0 || len(u.Tracked) != 1 || u.Tracked[0].RepoFullName != "org/renamed" {
		t.Fatal("unexpected workspace", err)
	}
	canWrite = false
	u, err = read(true, 42)
	if err != nil || lists.Load() != 1 || len(u.PipelineRepos()) != 0 || len(u.Tracked) != 0 {
		t.Fatal("public readability granted access", err)
	}
	status = 404
	u, err = read(true, 42)
	if err != nil || len(u.Tracked) != 0 {
		t.Fatal("lost repository access retained", err)
	}
	status = 401
	if _, err = read(true, 42); !errors.Is(err, ErrDenied) {
		t.Fatal("revoked token accepted", err)
	}
	status = 503
	if _, err = read(true, 42); err == nil || errors.Is(err, ErrDenied) {
		t.Fatal("temporary outage must not use stale data or revoke the session", err)
	}
	u, err = read(true)
	if err != nil || len(u.Repositories) != 0 || lists.Load() != 1 {
		t.Fatal("empty workspace enumerated repositories", err)
	}
	u, err = read(false, 42)
	if err != nil || len(u.Repositories) != 1 || lists.Load() != 2 {
		t.Fatal("picker requires complete scope", err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceReadNeverShortcutsWrites(t *testing.T) {
	var connected bool
	m := NewMiddleware(nil, make([]byte, 32), make([]byte, 32), false, func(_ context.Context, s string, limited bool) (*ContextUser, error) {
		if s != "key" {
			t.Fatal("unexpected session")
		}
		connected = limited
		return &ContextUser{ID: 7}, nil
	})
	cookie := httptest.NewRecorder()
	if err := m.SetSessionCookie(cookie, "key", 3600); err != nil {
		t.Fatal(err)
	}
	h := m.WorkspaceRead(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, method := range []string{"GET", "POST", "DELETE"} {
		r := httptest.NewRequest(method, "/dashboard", nil)
		r.AddCookie(cookie.Result().Cookies()[0])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 || connected != (method == "GET") {
			t.Fatal(method, w.Code, connected)
		}
	}
}

func TestOAuthPageOrderAndFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		var active, peak, waiting atomic.Int32
		started := make(chan struct{})
		ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
		c := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			n, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if n < 1 || n > 5 {
				return workspaceResponse(r, 500, "{}"), nil
			}
			v := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); v > old; old = peak.Load() {
				if peak.CompareAndSwap(old, v) {
					break
				}
			}
			if !fail && (n == 2 || n == 3) {
				if waiting.Add(1) == 2 {
					close(started)
				}
				select {
				case <-started:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}

			if n == 4 && fail {
				return workspaceResponse(r, 503, "{}"), nil
			}
			result := workspaceResponse(r, 200, fmt.Sprintf(`[{"id":%d,"name":"repo","owner":{"login":"org"}}]`, n))
			if n < 5 {
				result.Header.Set("Link", fmt.Sprintf(`<https://api.github.com/user/repos?page=%d>; rel="next", <https://api.github.com/user/repos?page=5>; rel="last"`, n+1))
			}
			return result, nil
		})})
		repos, err := oauthRepositories(ctx, c)
		stop()
		if fail {
			if err == nil || len(repos) > 0 {
				t.Fatal("partial permission list returned")
			}
			continue
		}
		if err != nil || len(repos) != 5 || peak.Load() < 2 || peak.Load() > 3 {
			t.Fatalf("unexpected pages %v concurrent %d err %v", len(repos), peak.Load(), err)
		}
		for i, repo := range repos {
			if repo.ID != int64(i+1) {
				t.Fatal("out of order")
			}
		}
	}
}
