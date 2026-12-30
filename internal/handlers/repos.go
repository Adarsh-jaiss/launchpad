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
	tracked, err := h.trackedRepos.ListByUser(r.Context(), user.ID)
	if err != nil {
		http.Error(w, "bookmarks unavailable", 503)
		return
	}
	trackedSet := make(map[string]bool, len(tracked))
	for _, t := range visibleTracked(user, tracked) {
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
	renderer.Page(w, "repos", data)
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
	repos, err := h.trackedRepos.ListByUser(r.Context(), user.ID)
	if err != nil {
		http.Error(w, "failed to load repos", 503)
		return
	}
	renderer.Partial(w, "sidebar_repos", map[string]any{"Repos": visibleTracked(user, repos)})
}

func (h *ReposHandler) RepoDetail(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	repo := auth.Repository(r.Context())
	tracked, err := h.trackedRepos.IsTracked(r.Context(), user.ID, repo.ID)
	if err != nil {
		http.Error(w, "bookmarks unavailable", 503)
		return
	}
	renderer.Page(w, "repo_detail", map[string]any{"User": user, "Repo": repo, "Tracked": tracked, "ActivePage": "repos"})
}

func visibleTracked(user *auth.ContextUser, repos []models.TrackedRepo) []models.TrackedRepo {
	allowed := make(map[int64]gh.Repo, len(user.Repositories))
	for _, repo := range user.Repositories {
		allowed[repo.ID] = repo
	}
	visible := make([]models.TrackedRepo, 0, len(repos))
	for _, bookmark := range repos {
		if repo, ok := allowed[bookmark.RepoID]; ok {
			bookmark.RepoOwner, bookmark.RepoName, bookmark.RepoFullName = repo.Owner, repo.Name, repo.FullName
			visible = append(visible, bookmark)
		}
	}
	return visible
}
