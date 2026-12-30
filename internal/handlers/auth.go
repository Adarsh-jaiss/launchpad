package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/models"
	"golang.org/x/oauth2"
)

type AuthHandler struct {
	access         auth.Access
	oauthConfig    *oauth2.Config
	sessions       *auth.SessionStore
	users          *models.UserStore
	authMiddleware *auth.Middleware
	encryptionKey  []byte
	secureCookies  bool
}

func NewAuthHandler(oauthConfig *oauth2.Config, sessions *auth.SessionStore, users *models.UserStore, authMiddleware *auth.Middleware, encryptionKey []byte, secureCookies bool, access auth.Access) *AuthHandler {
	return &AuthHandler{
		access:         access,
		oauthConfig:    oauthConfig,
		sessions:       sessions,
		users:          users,
		authMiddleware: authMiddleware,
		encryptionKey:  encryptionKey,
		secureCookies:  secureCookies,
	}
}

func (h *AuthHandler) LoginPage(w http.ResponseWriter, r *http.Request) {
	// If already logged in, redirect to dashboard
	if user := auth.UserFromContext(r.Context()); user != nil {
		http.Redirect(w, r, "/pipelines", http.StatusSeeOther)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	renderer.Page(w, "login", map[string]bool{
		"OAuth": h.access.OAuth,
		"Retry": r.URL.Query().Get("retry") == "1",
	})
}

func (h *AuthHandler) BeginOAuth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	state, err := generateState()
	if err != nil {
		slog.Error("generate oauth state", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	verifier := oauth2.GenerateVerifier()
	encoded, err := h.authMiddleware.EncodeState(auth.OAuthState{State: state, Verifier: verifier})
	if err != nil {
		http.Error(w, "could not initiate sign in", 500)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "oauth_state",
		Value:    encoded,
		Path:     "/",
		MaxAge:   300, // 5 minutes
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})

	url := h.oauthConfig.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
	http.Redirect(w, r, url, http.StatusTemporaryRedirect)
}

func (h *AuthHandler) Callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	var actor int64
	outcome := "denied"
	defer func() {
		if outcome != "succeeded" {
			auditCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer stop()
			if _, err := h.access.DB.Exec(auditCtx, "INSERT INTO audit_logs(actor_id,action,target,outcome) VALUES(NULLIF($1::bigint,0),'sign_in','session',$2)", actor, outcome); err != nil {
				slog.Error("sign-in audit unavailable")
			}
		}
	}()
	// Leave the callback URL behind. A stale tab must not invalidate a newer
	// tab's state cookie or start another authorization without a user action.
	stateCookie, err := r.Cookie("oauth_state")
	if err != nil {
		http.Redirect(w, r, "/login?retry=1", http.StatusSeeOther)
		return
	}

	exchange, err := h.authMiddleware.DecodeState(stateCookie.Value)
	state, verifier := exchange.State, exchange.Verifier
	if err != nil || len(state) != 32 || len(verifier) != 43 || r.URL.Query().Get("state") != state {
		http.Redirect(w, r, "/login?retry=1", http.StatusSeeOther)
		return
	}

	// Clear state cookie
	http.SetCookie(w, &http.Cookie{
		Name:     "oauth_state",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.secureCookies,
	})

	// Exchange code for token
	code := r.URL.Query().Get("code")
	if code == "" || r.URL.Query().Has("error") {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	token, err := h.oauthConfig.Exchange(r.Context(), code, oauth2.VerifierOption(verifier))
	if err != nil {
		slog.Warn("oauth token exchange failed")
		http.Error(w, "authentication failed", http.StatusUnauthorized)
		return
	}

	// Fetch GitHub user info
	ghUser, err := auth.FetchGitHubUser(r.Context(), token)
	if err != nil || ghUser.ID <= 0 {
		outcome = "failed"
		slog.Warn("github identity unavailable")
		http.Error(w, "failed to fetch user info", http.StatusInternalServerError)
		return
	}

	actor = ghUser.ID
	if _, _, err = h.access.Resolve(ctx, actor, token.AccessToken); err != nil {
		if errors.Is(err, auth.ErrDenied) {
			http.Error(w, "access denied", http.StatusForbidden)
		} else {
			outcome = "failed"
			http.Error(w, "access check unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	outcome = "failed"
	// Encrypt token for storage
	encryptedToken, err := auth.EncryptToken(token.AccessToken, h.encryptionKey)
	if err != nil {
		slog.Error("encrypt token", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Upsert user
	user := &models.User{
		ID:         ghUser.ID,
		Login:      ghUser.Login,
		Name:       ghUser.Name,
		AvatarURL:  ghUser.AvatarURL,
		OAuthToken: encryptedToken,
		TokenScope: strings.Join(h.oauthConfig.Scopes, ","),
	}
	if err := h.users.Upsert(r.Context(), user); err != nil {
		slog.Error("user persistence failed")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Create session
	ipAddress := r.RemoteAddr
	// Strip port from address for PostgreSQL inet compatibility
	if host, _, err := net.SplitHostPort(ipAddress); err == nil {
		ipAddress = host
	}

	session, err := h.sessions.Create(r.Context(), ghUser.ID, ipAddress, r.UserAgent())
	if err != nil {
		slog.Error("session persistence failed")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Set session cookie
	if err := h.authMiddleware.SetSessionCookie(w, session.ID, int(session.ExpiresAt.Sub(session.CreatedAt).Seconds())); err != nil {
		slog.Error("set session cookie", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	outcome = "succeeded"
	if h.access.OAuth {
		http.Redirect(w, r, "/repos", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/pipelines", http.StatusSeeOther)
}

func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if err := h.authMiddleware.Revoke(r); err != nil {
		http.Error(w, "could not revoke session", http.StatusServiceUnavailable)
		return
	}
	h.authMiddleware.ClearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func generateState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
