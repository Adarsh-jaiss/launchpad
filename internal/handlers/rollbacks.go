package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
)

func (h Actions) Rollbacks(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	repos := serviceRepos(u)
	byID := make(map[int64]gh.Repo, len(repos))
	for _, repo := range repos {
		byID[repo.ID] = repo
	}
	var selected int64
	if v := r.URL.Query().Get("repo"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "Invalid repository", 400)
			return
		}
		if _, ok := byID[id]; !ok {
			http.Error(w, "Connect this repository first", 403)
			return
		}
		selected = id
	}
	var history []control.Rollback
	if u.Preview {
		for _, item := range []control.Rollback{
			{RepoID: 101, WorkflowID: 2, Action: "plan", From: "42", To: "41", Actor: "preview-user", Reason: "Review staging downgrade", State: "succeeded", Created: time.Now().Add(-3 * time.Minute)},
			{RepoID: 102, WorkflowID: 2, Action: "apply", From: "18", To: "17", Actor: "agarcia", Reason: "Recover staging after a failed migration", State: "succeeded", Created: time.Now().Add(-2 * time.Hour)},
			{RepoID: 102, WorkflowID: 2, Action: "plan", From: "18", To: "17", Actor: "agarcia", Reason: "Check the backup and affected tables", State: "succeeded", Created: time.Now().Add(-125 * time.Minute)},
		} {
			if selected == 0 || selected == item.RepoID {
				history = append(history, item)
			}
		}
	} else {
		var err error
		history, err = h.Service.Rollbacks(r.Context(), u, selected)
		if errors.Is(err, control.ErrDenied) {
			http.Error(w, "Access denied", 403)
			return
		}
		if err != nil {
			http.Error(w, "Rollback history unavailable", 503)
			return
		}
	}
	renderer.Page(w, "rollbacks", map[string]any{"User": u, "ActivePage": "rollbacks", "Repos": repos, "ByID": byID, "Selected": selected, "History": history})
}
