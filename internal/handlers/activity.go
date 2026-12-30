package handlers

import (
	"net/http"
	"strconv"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
)

type event struct {
	Action, Outcome, Actor, Repo string
	Created                      time.Time
}

// Activity includes personal session events and actions on currently visible repositories.
func (p Pipelines) Activity(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var events []event
	if u.Preview {
		for i, v := range []string{"actions.dispatch.running", "service.register", "actions.rerun.succeeded", "workflow.approve", "repository.connect", "sign_in"} {
			e := event{Action: v, Outcome: "succeeded", Actor: "preview-user", Created: time.Now().Add(-time.Duration(3+i*12) * time.Minute)}
			if i == 0 {
				e.Outcome = "requested"
			}
			if i < 5 {
				e.Repo = mockTrackedRepos[i%3].RepoFullName
			}
			events = append(events, e)
		}
	} else {
		ids := scope(u)
		visible := map[string]string{}
		for _, repo := range u.PipelineRepos() {
			visible[strconv.FormatInt(repo.ID, 10)] = repo.FullName
		}
		rows, err := p.Store.DB.Query(r.Context(), `SELECT a.action,a.outcome,coalesce(u.login,'System'),split_part(a.target,'/',1),a.created_at
    FROM audit_logs a LEFT JOIN users u ON u.id=a.actor_id
    WHERE (a.actor_id=$1 AND a.action IN ('sign_in','session_removed','integration.connect','integration.disconnect'))
    OR ((a.action LIKE 'workflow.%' OR a.action LIKE 'actions.%' OR a.action LIKE 'repository.%' OR a.action LIKE 'service.%')
    AND split_part(a.target,'/',1)=ANY(SELECT unnest($2::bigint[])::text))
    ORDER BY a.id DESC LIMIT 80`, u.ID, ids)
		if err != nil {
			http.Error(w, "Activity unavailable", 503)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var e event
			var repo string
			if rows.Scan(&e.Action, &e.Outcome, &e.Actor, &repo, &e.Created) != nil {
				http.Error(w, "Activity unavailable", 503)
				return
			}
			e.Repo = visible[repo]
			events = append(events, e)
		}
		if rows.Err() != nil {
			http.Error(w, "Activity unavailable", 503)
			return
		}
	}
	renderer.Page(w, "activity", map[string]any{"ActivePage": "activity", "User": u, "Events": events})
}
