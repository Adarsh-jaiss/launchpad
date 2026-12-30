package handlers

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/models"
)

type ReposHandler struct{ trackedRepos *models.TrackedRepoStore }

func NewReposHandler(trackedRepos *models.TrackedRepoStore) *ReposHandler {
	return &ReposHandler{trackedRepos: trackedRepos}
}

type repositoryPage struct {
	Repos []gh.Repo `json:"repositories"`
	Next  string    `json:"next_cursor,omitempty"`
}

// The complete GitHub scope is already available from the authorization check.
// Page in that scope so a cursor cannot expose an inaccessible repository.
func repositories(repos []gh.Repo, q url.Values) (repositoryPage, error) {
	const size = 30
	invalid := errors.New("invalid repository filter or cursor")
	var page repositoryPage
	for key, v := range q {
		if len(v) != 1 || len(v[0]) > 256 || !slices.Contains([]string{"q", "visibility", "sort", "cursor"}, key) {
			return page, invalid
		}
	}
	visibility, order := q.Get("visibility"), q.Get("sort")
	if !slices.Contains([]string{"", "public", "private", "internal"}, visibility) || !slices.Contains([]string{"", "name", "pushed"}, order) {
		return page, invalid
	}
	query := strings.ToLower(strings.TrimSpace(q.Get("q")))
	page.Repos = make([]gh.Repo, 0)
	for _, repo := range repos {
		if visibility != "" && repo.Visibility != visibility {
			continue
		}
		if strings.Contains(strings.ToLower(repo.FullName+" "+repo.Description), query) {
			page.Repos = append(page.Repos, repo)
		}
	}
	slices.SortFunc(page.Repos, func(a, b gh.Repo) int {
		if order == "pushed" {
			if a.PushedAt == nil && b.PushedAt != nil {
				return 1
			}
			if a.PushedAt != nil && b.PushedAt == nil {
				return -1
			}
			if a.PushedAt != nil && !a.PushedAt.Equal(*b.PushedAt) {
				return b.PushedAt.Compare(*a.PushedAt)
			}
		}
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	if cursor := q.Get("cursor"); cursor != "" {
		id, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || id <= 0 {
			return page, invalid
		}
		i := slices.IndexFunc(page.Repos, func(repo gh.Repo) bool { return repo.ID == id })
		if i < 0 {
			return page, invalid
		}
		page.Repos = page.Repos[i+1:]
	}
	if len(page.Repos) > size {
		page.Repos = page.Repos[:size]
		page.Next = strconv.FormatInt(page.Repos[size-1].ID, 10)
	}
	return page, nil
}

// List returns a scoped repository page.
func (h *ReposHandler) List(w http.ResponseWriter, r *http.Request) {
	page, err := repositories(auth.UserFromContext(r.Context()).Repositories, r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(page)
}

// Detail resolves a stable ID only against the current user's repository scope.
func (h *ReposHandler) Detail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid repository ID", 400)
		return
	}
	for _, repo := range auth.UserFromContext(r.Context()).Repositories {
		if repo.ID == id {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(repo)
			return
		}
	}
	http.Error(w, "repository access denied", 403)
}

func (h *ReposHandler) ReposPage(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	trackedSet := make(map[string]bool, len(user.Tracked))
	for _, t := range user.Tracked {
		trackedSet[t.RepoFullName] = true
	}
	renderRepositories(w, r, user.Repositories, trackedSet)
}

func renderRepositories(w http.ResponseWriter, r *http.Request, repos []gh.Repo, tracked map[string]bool) {
	q := r.URL.Query()
	page, err := repositories(repos, q)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	next := ""
	if page.Next != "" {
		q.Set("cursor", page.Next)
		next = "/repos?" + q.Encode()
	}
	data := map[string]any{"User": auth.UserFromContext(r.Context()), "Repos": page.Repos, "TrackedSet": tracked, "ActivePage": "repos", "Query": q, "Next": next}
	if r.URL.Path == "/repos/search" {
		renderer.Partial(w, "repo_list", data)
		return
	}
	var available []gh.Repo
	for _, repo := range repos {
		if !tracked[repo.FullName] {
			available = append(available, repo)
		}
	}
	data["Available"] = available
	renderer.Page(w, "repos", data)
}

// Recheck all submitted IDs against the complete current GitHub scope. Never
// connect a new repository merely because it appeared after the page loaded.
func selectedRepos(repos []gh.Repo, values []string) ([]models.TrackedRepo, error) {
	if len(values) == 0 || len(values) > len(repos) {
		return nil, auth.ErrDenied
	}
	byID := make(map[int64]gh.Repo, len(repos))
	for _, repo := range repos {
		byID[repo.ID] = repo
	}
	selected := make([]models.TrackedRepo, 0, len(values))
	for _, v := range values {
		id, err := strconv.ParseInt(v, 10, 64)
		repo, ok := byID[id]
		if err != nil || !ok || id <= 0 {
			return nil, auth.ErrDenied
		}
		selected = append(selected, models.TrackedRepo{RepoID: id, RepoOwner: repo.Owner, RepoName: repo.Name})
		delete(byID, id)
	}
	return selected, nil
}

func (h *ReposHandler) ConnectSelected(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if r.ParseForm() != nil || len(r.PostForm["repo"]) == 0 {
		http.Error(w, "Choose at least one repository", 400)
		return
	}
	repos, err := selectedRepos(user.Repositories, r.PostForm["repo"])
	if err != nil {
		http.Error(w, "Repository access changed. Refresh the list and select again.", 403)
		return
	}
	if err = h.trackedRepos.AddMany(r.Context(), user.ID, repos); err != nil {
		http.Error(w, "Could not connect repositories", 503)
		return
	}
	http.Redirect(w, r, "/pipelines", http.StatusSeeOther)
}

func (h *ReposHandler) TrackRepo(w http.ResponseWriter, r *http.Request) {
	repo := auth.Repository(r.Context())
	if err := h.trackedRepos.Add(r.Context(), auth.UserFromContext(r.Context()).ID, repo.ID, repo.Owner, repo.Name); err != nil {
		http.Error(w, "failed to track", 503)
		return
	}
	w.Header().Set("HX-Trigger", `{"showToast":{"message":"Repository connected","type":"success"},"refreshSidebar":true}`)
	renderer.Partial(w, "repo_card", map[string]any{"Repo": repo, "Tracked": true})
}

func (h *ReposHandler) UntrackRepo(w http.ResponseWriter, r *http.Request) {
	repo := auth.Repository(r.Context())
	if err := h.trackedRepos.Remove(r.Context(), auth.UserFromContext(r.Context()).ID, repo.ID); err != nil {
		http.Error(w, "failed to untrack", 503)
		return
	}
	w.Header().Set("HX-Trigger", `{"showToast":{"message":"Repository disconnected","type":"info"},"refreshSidebar":true}`)
	renderer.Partial(w, "repo_card", map[string]any{"Repo": repo, "Tracked": false})
}

func (h *ReposHandler) SidebarRepos(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	renderer.Partial(w, "sidebar_repos", map[string]any{"Repos": user.Tracked})
}

func (h *ReposHandler) RepoDetail(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	repo := auth.Repository(r.Context())
	tracked := slices.ContainsFunc(user.Tracked, func(t models.TrackedRepo) bool { return t.RepoID == repo.ID })
	renderer.Page(w, "repo_detail", map[string]any{"User": user, "Repo": repo, "Tracked": tracked, "ActivePage": "repos"})
}
