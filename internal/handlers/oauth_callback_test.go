package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/pashagolub/pgxmock/v4"
)

func TestOAuthCallbackRecovery(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	middleware := auth.NewMiddleware(nil, make([]byte, 32), make([]byte, 32), true, nil)
	h := &AuthHandler{authMiddleware: middleware, secureCookies: true, access: auth.Access{OAuth: true, DB: db}}
	state := strings.Repeat("a", 32)
	encoded, err := middleware.EncodeState(auth.OAuthState{State: state, Verifier: strings.Repeat("b", 43)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, cookie, query, target string
		clear                       bool
	}{
		{"missing", "", "state=" + state + "&code=private", "/login?retry=1", false},
		{"tampered", "bad", "state=" + state + "&code=private", "/login?retry=1", false},
		{"stale tab", encoded, "state=old&code=private", "/login?retry=1", false},
		{"declined", encoded, "state=" + state + "&error=access_denied", "/login", true},
		{"missing code", encoded, "state=" + state, "/login", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db.ExpectExec("INSERT INTO audit_logs").WithArgs(int64(0), "denied").WillReturnResult(pgxmock.NewResult("INSERT", 1))
			r := httptest.NewRequest("GET", "/auth/github/callback?"+tc.query, nil)
			if tc.cookie != "" {
				r.AddCookie(&http.Cookie{Name: "oauth_state", Value: tc.cookie})
			}
			w := httptest.NewRecorder()
			h.Callback(w, r)
			if w.Code != 303 || w.Header().Get("Location") != tc.target || strings.Contains(w.Body.String(), "private") {
				t.Fatal("callback did not return to the expected sign-in page")
			}
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatal("missing callback privacy headers")
			}
			cookies := w.Result().Cookies()
			if tc.clear {
				if len(cookies) != 1 || cookies[0].Name != "oauth_state" || cookies[0].MaxAge != -1 {
					t.Fatal("expected only a state cookie deletion")
				}
			} else if len(cookies) != 0 {
				t.Fatal("a stale callback must leave other sign-in attempts alone")
			}
			if err := db.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWorkflowScopeOnlyOnBoundGrant(t *testing.T) {
	cfg := auth.NewOAuthConfig("fixture", "fixture", "https://app.example")
	cfg.Scopes = []string{"repo"}
	m := auth.NewMiddleware(nil, make([]byte, 32), make([]byte, 32), true, nil)
	h := &AuthHandler{oauthConfig: cfg, authMiddleware: m, secureCookies: true}
	for _, flow := range []auth.OAuthState{{WorkflowUser: 7, RepoID: 51}, {}} {
		w := httptest.NewRecorder()
		h.begin(w, httptest.NewRequest("GET", "/auth/github", nil), flow)
		target, err := w.Result().Location()
		if err != nil {
			t.Fatal(err)
		}
		scope := target.Query().Get("scope")
		if (flow.WorkflowUser != 0 && (scope != "repo workflow" || w.Code != 303)) || (flow.WorkflowUser == 0 && (scope != "repo" || w.Code != 307)) {
			t.Fatal("scope leaked", scope)
		}
		state, err := m.DecodeState(w.Result().Cookies()[0].Value)
		if err != nil || state.State != target.Query().Get("state") || state.WorkflowUser != flow.WorkflowUser || state.RepoID != flow.RepoID {
			t.Fatal("incorrect authorization binding")
		}
	}
}
