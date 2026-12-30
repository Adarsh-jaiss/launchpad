package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
)

// Pipelines exposes the same scoped snapshot to browsers and API clients.
type Pipelines struct {
	Store    monitor.Store
	Stopping <-chan struct{}
}

func scope(user *auth.ContextUser) []int64 {
	ids := make([]int64, 0, len(user.Repositories))
	for _, repo := range user.Repositories {
		if user.Connected == nil || user.Connected[repo.ID] {
			ids = append(ids, repo.ID)
		}
	}
	return ids
}

func (p Pipelines) snapshot(w http.ResponseWriter, r *http.Request) (monitor.Snapshot, bool) {
	f, err := monitor.ParseFilter(r.URL.Query())
	if err != nil {
		http.Error(w, "invalid filters", 400)
		return monitor.Snapshot{}, false
	}
	ids := scope(auth.UserFromContext(r.Context()))
	if f.RepoID != 0 && !slices.Contains(ids, f.RepoID) {
		http.Error(w, "repository access denied", 403)
		return monitor.Snapshot{}, false
	}
	if f.ServiceID > 0 {
		if !p.Store.OAuth || len(ids) == 0 {
			http.Error(w, "service access denied", 403)
			return monitor.Snapshot{}, false
		}
		repo, err := p.Store.ServiceRepository(r.Context(), ids, f.ServiceID)
		if err != nil {
			http.Error(w, "service filters unavailable", 503)
			return monitor.Snapshot{}, false
		}
		if repo == 0 {
			http.Error(w, "service access denied", 403)
			return monitor.Snapshot{}, false
		}
		if f.RepoID == 0 {
			f.RepoID = repo
		}
	}
	page, err := p.Store.Runs(r.Context(), ids, f)
	if err != nil {
		http.Error(w, "pipelines unavailable", 503)
		return monitor.Snapshot{}, false
	}
	if p.Store.OAuth {
		err = p.Store.DB.QueryRow(r.Context(), `SELECT CASE WHEN count(*)=count(synced_at) THEN min(synced_at) END,
   coalesce(max(sync_failure),'') FROM tracked_repos WHERE user_id=$1 AND github_repo_id=ANY($2::bigint[])
   AND ($3::bigint=0 OR github_repo_id=$3)`, auth.UserFromContext(r.Context()).ID, ids, f.RepoID).Scan(&page.LastSync, &page.SyncError)
		if err != nil {
			http.Error(w, "connection status unavailable", 503)
			return monitor.Snapshot{}, false
		}
		page.Stale = len(ids) > 0 && (page.LastSync == nil || page.SyncError != "" || time.Since(*page.LastSync) > 3*time.Minute)
	}
	return page, true
}

// List returns the cursor-paginated organization feed.
func (p Pipelines) List(w http.ResponseWriter, r *http.Request) {
	page, ok := p.snapshot(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(page)
}

// Page renders either the complete feed or the refreshed run list.
func (p Pipelines) Page(w http.ResponseWriter, r *http.Request) {
	page, ok := p.snapshot(w, r)
	if !ok {
		return
	}
	var services []serviceView
	if p.Store.OAuth && r.Header.Get("HX-Target") != "pipeline-results" {
		var err error
		services, err = p.services(r, 0)
		if err != nil {
			http.Error(w, "Service filters unavailable", 503)
			return
		}
	}
	renderPipelines(w, r, page, p.Store.Org, false, services...)
}

func renderPipelines(w http.ResponseWriter, r *http.Request, page monitor.Snapshot, org string, preview bool, services ...serviceView) {
	q := r.URL.Query()
	next := ""
	if page.Next != "" {
		nextQuery := r.URL.Query()
		nextQuery.Set("cursor", page.Next)
		next = "/pipelines?" + nextQuery.Encode()
	}
	data := map[string]any{"User": auth.UserFromContext(r.Context()), "ActivePage": "pipelines", "Page": page,
		"Org": org, "URL": r.URL.RequestURI(), "Next": next, "Query": q, "Statuses": monitor.Statuses, "Preview": preview, "Services": services}
	if r.Header.Get("HX-Target") == "pipeline-results" {
		renderer.Partial(w, "pipeline_list", data)
		return
	}
	renderer.Page(w, "pipelines", data)
}

// Events emits data-free invalidations only. Each snapshot reauthorizes the user.
// Bound stream lifetime so reconnects also refresh the authorization scope.
func (p Pipelines) Events(w http.ResponseWriter, r *http.Request) {
	ids := scope(auth.UserFromContext(r.Context()))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	control := http.NewResponseController(w)
	if err := control.SetWriteDeadline(time.Now().Add(100 * time.Second)); err != nil {
		return
	}
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	end := time.NewTimer(90 * time.Second)
	defer end.Stop()
	var previous time.Time
	for {
		revision, err := p.Store.Revision(r.Context(), ids)
		if err != nil {
			return
		}
		message := ": heartbeat\n\n"
		if !revision.Equal(previous) {
			message = "event: refresh\ndata: {}\n\n"
			previous = revision
		}
		if _, err = fmt.Fprint(w, message); err != nil || control.Flush() != nil {
			return
		}
		select {
		case <-p.Stopping:
			return
		case <-end.C:
			return
		case <-r.Context().Done():
			return
		case <-poll.C:
		}
	}
}

// Pipelines uses a local fixture only in the loopback preview.
func (h *DevPreviewHandler) Pipelines(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	u.Repositories = mockRepos
	now := time.Now()
	page := monitor.Snapshot{LastSync: &now}
	f, err := monitor.ParseFilter(r.URL.Query())
	if err != nil {
		http.Error(w, "invalid filter", 400)
		return
	}
	services, _ := (Pipelines{}).services(r, 0)
	for _, run := range previewRuns() {
		if f.ServiceID != 0 && !slices.ContainsFunc(services, func(v serviceView) bool {
			return v.ID == f.ServiceID && v.RepoID == run.RepoID && v.WorkflowID == run.WorkflowID
		}) {
			continue
		}
		if f.RepoID != 0 && f.RepoID != run.RepoID || f.Status != "" && f.Status != run.Status && f.Status != run.Conclusion ||
			f.Branch != "" && f.Branch != run.Branch || f.Actor != "" && f.Actor != run.Actor || f.Workflow != "" && f.Workflow != run.Workflow ||
			f.From != nil && run.Created.Before(*f.From) || f.Until != nil && !run.Created.Before(*f.Until) ||
			!strings.Contains(strings.ToLower(fmt.Sprint(run.Title, " ", run.Workflow, " ", run.Repo, " ", run.ID)), strings.ToLower(f.Search)) {
			continue
		}
		page.Runs = append(page.Runs, run)
	}
	renderPipelines(w, r, page, mockRepos[0].Owner, true, services...)
}
