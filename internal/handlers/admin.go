package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
)

// Me returns only public identity and the current read scope.
func Me(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"id": u.ID, "login": u.Login, "role": u.Role, "repository_ids": scope(u), "cloudflare_enabled": u.CloudflareEnabled()})
}

// RevokeSessions records the decision and deletion in one statement.
func (h *AuthHandler) RevokeSessions(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	target, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || target <= 0 {
		http.Error(w, "invalid user ID", 400)
		return
	}
	var allowed bool
	err = h.access.DB.QueryRow(r.Context(), `
 WITH decision AS (SELECT EXISTS (SELECT FROM role_bindings WHERE github_user_id=$1 AND role='admin') AS allowed),
 removed AS (DELETE FROM sessions WHERE user_id=$2 AND (SELECT allowed FROM decision)),
 logged AS (INSERT INTO audit_logs(actor_id,action,target,outcome)
 SELECT $1,'revoke_sessions',($2::bigint)::text,CASE WHEN allowed THEN 'succeeded' ELSE 'denied' END FROM decision)
 SELECT allowed FROM decision`, u.ID, target).Scan(&allowed)
	if err != nil {
		http.Error(w, "session revocation unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "admin required", 403)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
