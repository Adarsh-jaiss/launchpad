package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
)

type serviceView struct {
	monitor.ServiceRecord
	Repo   gh.Repo
	Manage bool
}

func serviceRepos(u *auth.ContextUser) []gh.Repo {
	if u.Preview {
		return mockRepos[:4]
	}
	return u.PipelineRepos()
}

func (p Pipelines) services(r *http.Request, id int64) ([]serviceView, error) {
	u := auth.UserFromContext(r.Context())
	var records []monitor.ServiceRecord
	if u.Preview {
		records = sampleServices()
	} else {
		var err error
		records, err = p.Store.Services(r.Context(), scope(u), id)
		if err != nil {
			return nil, err
		}
	}
	return serviceViews(u, records, id), nil
}

func serviceViews(u *auth.ContextUser, records []monitor.ServiceRecord, id int64) []serviceView {
	repos := map[int64]gh.Repo{}
	for _, repo := range serviceRepos(u) {
		repos[repo.ID] = repo
	}
	var out []serviceView
	for _, v := range records {
		repo, ok := repos[v.RepoID]
		if ok && (id == 0 || v.ID == id) {
			out = append(out, serviceView{v, repo, u.Preview || monitor.CanManageService(u, repo)})
		}
	}
	return out
}

func (p Pipelines) Services(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	var id int64
	if val := r.PathValue("id"); val != "" {
		var err error
		id, err = strconv.ParseInt(val, 10, 64)
		if err != nil || id < 1 {
			http.NotFound(w, r)
			return
		}
	}
	list, err := p.services(r, id)
	if err != nil {
		http.Error(w, "Service registry unavailable", 503)
		return
	}
	data := map[string]any{"User": user, "ActivePage": "services"}
	if id > 0 {
		if len(list) != 1 {
			http.NotFound(w, r)
			return
		}
		item := list[0]
		data["Service"] = item
		if item.Manage && !item.Archived && !item.Repo.Archived {
			if !p.workflowOptions(w, r, item.Repo.ID, data) {
				return
			}
		}
		renderer.Page(w, "service_detail", data)
		return
	}
	q := r.URL.Query()
	var selected int64
	if q.Get("repo") != "" {
		selected, err = strconv.ParseInt(q.Get("repo"), 10, 64)
		if err != nil || !slices.ContainsFunc(serviceRepos(user), func(v gh.Repo) bool { return v.ID == selected }) {
			http.Error(w, "Connect this repository first", 403)
			return
		}
	}
	var active, archived int
	var filtered []serviceView
	for _, v := range list {
		if selected != 0 && selected != v.RepoID {
			continue
		}
		if v.Archived {
			archived++
		} else {
			active++
		}
		if v.Archived == q.Has("archived") {
			filtered = append(filtered, v)
		}
	}
	data["Services"], data["ActiveCount"], data["ArchivedCount"], data["Archived"] = filtered, active, archived, q.Has("archived")
	data["Repos"], data["Selected"] = serviceRepos(user), selected
	data["CanCreate"] = slices.ContainsFunc(serviceRepos(user), func(repo gh.Repo) bool {
		return (selected == 0 || repo.ID == selected) && (user.Preview || monitor.CanManageService(user, repo))
	})
	renderer.Page(w, "services", data)
}

func (p Pipelines) workflowOptions(w http.ResponseWriter, r *http.Request, repo int64, data map[string]any) bool {
	if auth.UserFromContext(r.Context()).Preview {
		data["Options"] = []monitor.WorkflowChoice{{ID: 1, Name: "CI", Path: ".github/workflows/ci.yml"}, {ID: 2, Name: "Deploy", Path: ".github/workflows/deploy.yml"}}
		return true
	}
	choices, err := p.Store.WorkflowOptions(r.Context(), repo)
	if err != nil {
		http.Error(w, "Workflow list unavailable", 503)
		return false
	}
	data["Options"] = choices
	return true
}

func (p Pipelines) NewService(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	var choices []gh.Repo
	var selected gh.Repo
	for _, repo := range serviceRepos(user) {
		if !user.Preview && !monitor.CanManageService(user, repo) {
			continue
		}
		choices = append(choices, repo)
		if r.URL.Query().Get("repo") == strconv.FormatInt(repo.ID, 10) || !r.URL.Query().Has("repo") && selected.ID == 0 {
			selected = repo
		}
	}
	if selected.ID == 0 {
		http.Error(w, "Select a connected repository you administer", 403)
		return
	}
	item := serviceView{Repo: selected, Manage: true}
	item.Directory = "."
	data := map[string]any{"User": user, "ActivePage": "services", "Service": item, "Repos": choices}
	if p.workflowOptions(w, r, selected.ID, data) {
		renderer.Page(w, "service_new", data)
	}
}

func serviceInput(form url.Values) (v monitor.ServiceRecord, envs []string, err error) {
	for key, values := range form {
		if len(values) != 1 {
			return v, nil, monitor.ErrServiceInvalid
		}
		switch key {
		case "operation", "slug", "name", "team", "description", "directory", "dashboard", "environments":
		case "service", "revision", "workflow":
			if values[0] == "" && key == "workflow" {
				continue
			}
			value, e := strconv.ParseInt(values[0], 10, 64)
			if e != nil || value < 1 {
				return v, nil, monitor.ErrServiceInvalid
			}
			switch key {
			case "service":
				v.ID = value
			case "revision":
				v.Revision = value
			case "workflow":
				v.WorkflowID = value
			}
		default:
			return v, nil, monitor.ErrServiceInvalid
		}
	}
	get := func(k string) string { return strings.TrimSpace(form.Get(k)) }
	v.Name, v.Slug, v.Team, v.Directory, v.Description, v.DashboardURL = get("name"), get("slug"), get("team"), get("directory"), get("description"), get("dashboard")
	if input := get("environments"); input != "" {
		for _, e := range strings.Split(input, ",") {
			envs = append(envs, strings.TrimSpace(e))
		}
	}
	return v, envs, nil
}

func (p Pipelines) SaveService(w http.ResponseWriter, r *http.Request) {
	user, repo := auth.UserFromContext(r.Context()), auth.Repository(r.Context())
	if !monitor.CanManageService(user, repo) {
		http.Error(w, "Repository and workspace admin access required", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	item, envs, err := serviceInput(r.PostForm)
	var id int64
	if err == nil {
		id, err = p.Store.SaveService(r.Context(), user, repo, r.PostForm.Get("operation"), item.ID, item.Revision, item.ServiceSpec, envs)
	}
	switch {
	case err == nil:
		location := fmt.Sprintf("/services/%d", id)
		if r.Header.Get("X-Launchpad-Form") == "1" {
			w.Header().Set("Location", location)
			w.WriteHeader(204)
			return
		}
		http.Redirect(w, r, location, http.StatusSeeOther)
	case errors.Is(err, auth.ErrDenied):
		http.Error(w, "Check the repository connection, initial sync and admin permissions.", 403)
	case errors.Is(err, monitor.ErrServiceInvalid):
		http.Error(w, "Check the service slug, directory, HTTPS link and environment names. Use up to ten distinct environments.", 422)
	case errors.Is(err, monitor.ErrWorkflowUnavailable):
		http.Error(w, "This workflow is unavailable. Refresh and select an active workflow.", 422)
	case errors.Is(err, monitor.ErrServiceConflict):
		http.Error(w, "This service changed or a slug or environment is already in use. Refresh before retrying.", 409)
	default:
		http.Error(w, "Could not save the service. Check the registry before retrying.", 503)
	}
}

func sampleServices() []monitor.ServiceRecord {
	now := time.Now().Add(-2 * time.Minute)
	example := func(id int64, name, state, sha string, mins int) monitor.Environment {
		at := now.Add(-time.Duration(mins) * time.Minute)
		d := monitor.Deployment{ID: 600 + id, SHA: sha + strings.Repeat("a", 40-len(sha)), Ref: "main", State: state, Actor: "agarcia", Created: at, Reported: &at}
		prior := monitor.Deployment{ID: 500 + id, SHA: "cedbd14" + strings.Repeat("b", 33), Ref: "main", State: "inactive", Actor: "jsmith", Created: at.Add(-24 * time.Hour)}
		return monitor.Environment{ID: id, Name: name, Synced: &now, History: []monitor.Deployment{d, prior}}
	}
	return []monitor.ServiceRecord{
		{ID: 1, RepoID: 102, Revision: 1, ServiceSpec: monitor.ServiceSpec{Name: "Customer portal", Slug: "portal", Team: "Product", Directory: "web", Description: "Customer sign-in, account settings and billing.", WorkflowID: 1}, Workflow: "CI", WorkflowState: "active", LatestRun: "queued",
			Environments: []monitor.Environment{example(1, "web-staging", "success", "a83d67f", 7), example(2, "web-production", "success", "c09e35a", 120)}},
		{ID: 2, RepoID: 102, Revision: 1, ServiceSpec: monitor.ServiceSpec{Name: "Dashboard API", Slug: "dashboard-api", Team: "Platform", Directory: "api", Description: "HTTP API for the customer portal.", WorkflowID: 2}, Workflow: "Deploy", WorkflowState: "active", LatestRun: "failure",
			Environments: []monitor.Environment{example(3, "api-staging", "failure", "36ba2de", 43)}},
		{ID: 3, RepoID: 101, Revision: 1, ServiceSpec: monitor.ServiceSpec{Name: "Gateway", Slug: "gateway", Team: "Platform", Directory: ".", WorkflowID: 1}, Workflow: "CI", WorkflowState: "active", LatestRun: "success",
			Environments: []monitor.Environment{example(4, "production", "in_progress", "ea3a1bc", 1)}},
		{ID: 4, RepoID: 104, Revision: 1, ServiceSpec: monitor.ServiceSpec{Name: "Invoice worker", Slug: "invoice-worker", Team: "Payments", Directory: "jobs"}},
		{ID: 5, RepoID: 101, Revision: 2, Archived: true, ServiceSpec: monitor.ServiceSpec{Name: "Legacy gateway", Slug: "legacy-gateway", Team: "Platform", Directory: "legacy"}, Environments: []monitor.Environment{example(5, "legacy", "inactive", "de3aaf0", 700)}},
	}
}
