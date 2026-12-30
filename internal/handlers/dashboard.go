package handlers

import (
	"net/http"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/models"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
)

func window(r *http.Request) int {
	switch r.URL.Query().Get("days") {
	case "7":
		return 7
	case "30":
		return 30
	default:
		return 14
	}
}

func (p Pipelines) Dashboard(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	tracked, err := models.NewTrackedRepoStore(p.Store.DB).ListByUser(r.Context(), user.ID)
	if err != nil {
		http.Error(w, "Connections unavailable", 503)
		return
	}
	stats, err := p.Store.Overview(r.Context(), scope(user), window(r))
	if err != nil {
		http.Error(w, "Pipeline summary unavailable", 503)
		return
	}
	dashboard(w, r, stats, visibleTracked(user, tracked))
}

func dashboard(w http.ResponseWriter, r *http.Request, o monitor.Overview, repos []models.TrackedRepo) {
	renderer.Page(w, "dashboard", map[string]any{"User": auth.UserFromContext(r.Context()), "Repos": repos, "Stats": o, "ActivePage": "dashboard", "Period": len(o.Days)})
}

func (h *DevPreviewHandler) Dashboard(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	o := monitor.NewOverview(now, window(r))
	for i := range o.Days {
		offset := len(o.Days) - 1 - i
		o.Days[i].Passed = []int{21, 35, 26, 39, 16, 24, 30, 19, 37, 25, 31, 14, 28, 20}[offset%14]
		o.Days[i].Failed = []int{1, 0, 3, 1, 2, 0, 3, 1}[offset%8]
		o.Days[i].Other = offset % 3
	}
	o.Days[len(o.Days)-1].Active = 1
	o.Summarize()
	o.Recent = previewRuns()
	dashboard(w, r, o, mockTrackedRepos)
}

func previewRuns() []monitor.Run {
	var out []monitor.Run
	for i, run := range mockWorkflowRuns {
		repo := mockRepos[[]int{0, 1, 3}[i%3]]
		out = append(out, monitor.Run{ID: run.ID, Attempt: 1, Owner: repo.Owner, RepoID: repo.ID, Repo: repo.Name, Workflow: run.Name, Number: run.RunNumber, Title: run.DisplayTitle, Branch: run.HeadBranch, Actor: run.Actor, Event: run.Event, Status: run.Status, Conclusion: run.Conclusion, Created: run.CreatedAt})
	}
	return out
}
