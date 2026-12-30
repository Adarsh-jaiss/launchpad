package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/models"
	"github.com/gorilla/securecookie"
)

type contextKey string

const (
	userContextKey contextKey = "user"
	cookieName                = "launchpad_session"
)

type ContextUser struct {
	Preview           bool
	ID                int64
	Login             string
	Name              string
	AvatarURL         string
	OAuthToken        string `json:"-"`
	Role              string
	Repositories      []gh.Repo
	Connected         map[int64]bool
	Tracked           []models.TrackedRepo `json:"-"`
	CloudflareAccount string               `json:"-"`
	WorkflowAccess    bool                 `json:"-"`
	githubTime        time.Duration
}

func (u *ContextUser) OAuthMode() bool { return u.Connected != nil }
func (u *ContextUser) CloudflareEnabled() bool {
	return (u.OAuthMode() || u.Preview) && u.CloudflareAccount != ""
}

func (u *ContextUser) PipelineRepos() []gh.Repo {
	if u.Connected == nil {
		return u.Repositories
	}
	repos := make([]gh.Repo, 0, len(u.Connected))
	for _, r := range u.Repositories {
		if u.Connected[r.ID] {
			repos = append(repos, r)
		}
	}
	return repos
}

func UserFromContext(ctx context.Context) *ContextUser {
	u, _ := ctx.Value(userContextKey).(*ContextUser)
	return u
}

type Middleware struct {
	sessions      *SessionStore
	secureCookie  *securecookie.SecureCookie
	stateCookie   *securecookie.SecureCookie
	secureCookies bool
	getUserFunc   func(ctx context.Context, id int64) (*ContextUser, error)
}

func NewMiddleware(sessions *SessionStore, sessionSecret, encryptionKey []byte, secureCookies bool, getUserFunc func(ctx context.Context, id int64) (*ContextUser, error)) *Middleware {
	sc := securecookie.New(sessionSecret, nil)
	sc.MaxAge(0) // no max age on the encoding side; we handle expiry in DB

	return &Middleware{
		sessions:      sessions,
		secureCookie:  sc,
		stateCookie:   securecookie.New(sessionSecret, encryptionKey).MaxAge(300),
		secureCookies: secureCookies,
		getUserFunc:   getUserFunc,
	}
}

func (m *Middleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(cookieName)
		if err != nil {
			m.handleUnauth(w, r)
			return
		}

		var sessionID string
		if err := m.secureCookie.Decode(cookieName, cookie.Value, &sessionID); err != nil {
			m.handleUnauth(w, r)
			return
		}

		start := time.Now()
		session, err := m.sessions.Get(r.Context(), sessionID)
		if err != nil {
			m.handleUnauth(w, r)
			return
		}

		if session.ExpiresAt.Before(time.Now()) {
			m.sessions.Delete(r.Context(), sessionID)
			m.handleUnauth(w, r)
			return
		}

		user, err := m.getUserFunc(r.Context(), session.UserID)
		if err != nil {
			if errors.Is(err, ErrDenied) {
				m.ClearSessionCookie(w)
				_ = m.sessions.Delete(r.Context(), sessionID)
				http.Error(w, "access denied, sign in again", http.StatusForbidden)
			} else {
				http.Error(w, "access check unavailable", http.StatusServiceUnavailable)
			}
			return
		}

		w.Header().Add("Server-Timing", fmt.Sprintf("identity;dur=%.2f, github;dur=%.2f",
			(time.Since(start)-user.githubTime).Seconds()*1000, user.githubTime.Seconds()*1000))
		ctx := context.WithValue(r.Context(), userContextKey, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (m *Middleware) handleUnauth(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("HX-Request") == "true" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (m *Middleware) SetSessionCookie(w http.ResponseWriter, sessionID string, maxAge int) error {
	encoded, err := m.secureCookie.Encode(cookieName, sessionID)
	if err != nil {
		return err
	}

	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    encoded,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.secureCookies,
	})
	return nil
}

func (m *Middleware) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.secureCookies,
	})
}

// Revoke removes the server-side session even if the user's GitHub token expired.
func (m *Middleware) Revoke(r *http.Request) error {
	cookie, err := r.Cookie(cookieName)
	var id string
	if err != nil || m.secureCookie.Decode(cookieName, cookie.Value, &id) != nil {
		return nil
	}
	return m.sessions.Delete(r.Context(), id)
}

// OAuthState holds the short-lived PKCE exchange credentials.
type OAuthState struct {
	State, Verifier      string
	WorkflowUser, RepoID int64
}

// EncodeState protects the verifier and enforces expiry independently of browser behavior.
func (m *Middleware) EncodeState(v OAuthState) (string, error) {
	return m.stateCookie.Encode("oauth_state", v)
}

// DecodeState verifies the cookie before any token exchange can occur.
func (m *Middleware) DecodeState(s string) (OAuthState, error) {
	var v OAuthState
	err := m.stateCookie.Decode("oauth_state", s, &v)
	return v, err
}
