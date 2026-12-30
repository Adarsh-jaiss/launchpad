package handlers

import (
	"errors"
	"net/http"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
)

// RequireCloudflare also protects downloads and direct POSTs from old tabs.
func RequireCloudflare(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := auth.UserFromContext(r.Context())
		if u == nil || !u.CloudflareEnabled() {
			if r.Method == http.MethodGet && r.URL.Path == "/deployments" {
				http.Redirect(w, r, "/integrations?setup=cloudflare", http.StatusSeeOther)
			} else {
				http.Error(w, "Connect your account in Integrations first.", http.StatusForbidden)
			}
			return
		}
		next(w, r)
	}
}

func (h Actions) Integrations(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method == http.MethodGet {
		renderer.Page(w, "integrations", map[string]any{"User": u, "ActivePage": "integrations", "Setup": r.URL.Query().Get("setup") == "cloudflare", "Invalid": r.URL.Query().Get("error") == "account"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if r.ParseForm() != nil || len(r.PostForm["operation"]) != 1 {
		http.Error(w, "Invalid integration request", 400)
		return
	}
	op := r.PostForm.Get("operation")
	if op != "connect" && op != "disable" {
		http.Error(w, "Choose an integration action", 400)
		return
	}
	target := "/integrations"
	if op == "connect" {
		target = "/deployments"
	}
	if u.Preview {
		value := ""
		if op == "connect" {
			value = "on"
		}
		http.SetCookie(w, &http.Cookie{Name: auth.PreviewCloudCookie, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	} else {
		account, token := r.PostForm.Get("account"), r.PostForm.Get("token")
		if op == "connect" && (account == "" || len(r.PostForm["account"]) != 1 || len(r.PostForm["token"]) != 1) || op == "disable" && (account != "" || token != "") {
			http.Error(w, "Invalid account details", 400)
			return
		}
		err := h.Service.SetCloudflare(r.Context(), u, account, token)
		switch {
		case errors.Is(err, control.ErrAccount):
			target = "/integrations?setup=cloudflare&error=account"
		case errors.Is(err, control.ErrConflict), errors.Is(err, control.ErrStale), errors.Is(err, control.ErrInvalid):
			target = "/integrations"
		case err != nil:
			http.Error(w, "Could not change the integration. Check your connection and try again.", 503)
			return
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
