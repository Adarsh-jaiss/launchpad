package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
)

// Deployments lists only connected repositories and never renders a credential.
func (h Actions) Deployments(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	repos := user.PipelineRepos()
	if user.Preview {
		repos = []gh.Repo{mockRepos[0], mockRepos[1], mockRepos[2], mockRepos[3]}
	}
	data := map[string]any{"User": user, "Repos": repos, "ActivePage": "deployments", "Project": cf.Project{}}
	if len(repos) > 0 {
		selected := repos[0]
		if value := r.URL.Query().Get("repo"); value != "" {
			id, _ := strconv.ParseInt(value, 10, 64)
			for _, repo := range repos {
				if repo.ID == id {
					selected = repo
					break
				}
			}
			if selected.ID != id {
				http.Error(w, "Connect this repository first", 403)
				return
			}
		}
		data["Repo"], data["Slug"], data["Admin"] = selected, cf.Slug(selected.Name), user.Preview || user.Role == "admin" && selected.Admin && selected.Push && !selected.Archived
		if user.Preview {
			data["SetupHead"] = "a83d67f"
		}
		if user.Preview && selected.ID == 102 {
			data["Variables"] = []control.Variable{{Service: 0, Name: "API_URL"}, {Service: 1, Name: "DATABASE_URL"}}
			sampleDeployment(data)
		}
		if !user.Preview {
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			wf, p, project, err := h.Service.Project(ctx, selected.ID)
			if err != nil {
				http.Error(w, "Project unavailable", 503)
				return
			}
			if wf == 0 && data["Admin"] == true && user.WorkflowAccess {
				branch, err := control.ReviewedBranch(ctx, h.Service.Client(ctx, user.OAuthToken), selected)
				if err == nil {
					data["SetupHead"] = branch.GetCommit().GetSHA()
				}
			}
			if wf != 0 {
				if project.Account != user.CloudflareAccount {
					data["OtherAccount"] = true
					renderer.Page(w, "deployments", data)
					return
				}
				data["Project"], data["Policy"] = project, p
				if p.Ready && data["Admin"] == true {
					list, err := control.Variables(ctx, h.Service.Client(ctx, user.OAuthToken), selected.ID, p.ID, len(project.Services))
					data["Variables"], data["SecretError"] = list, err != nil
				}
				data["Endpoint"] = fmt.Sprintf("/api/v1/repos/%s/actions/%d", selected.FullName, wf)
				history, err := h.Service.CloudHistory(ctx, selected.ID, p.ID)
				if err != nil {
					http.Error(w, "History unavailable", 503)
					return
				}
				data["History"] = history
				active, err := h.Service.LatestRelease(ctx, p.ID)
				if err != nil {
					http.Error(w, "Release history unavailable", 503)
					return
				}
				data["Active"], data["Latest"] = active.ID, active
				if p.Ready && control.CanRun(user.Role, p.Kind, selected) {
					d, err := control.Inspect(ctx, h.Service.Client(ctx, user.OAuthToken), selected, wf)
					data["Head"], data["CanRun"] = d.Head, err == nil && p.Matches(d)
				}
			}
		}

	}
	renderer.Page(w, "deployments", data)
}

func (h Actions) Connect(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	// Publishing can take multiple GitHub round trips including indexing a new workflow.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(80 * time.Second))
	repo, user := auth.Repository(ctx), auth.UserFromContext(ctx)
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if r.ParseForm() != nil || len(r.URL.RawQuery) != 0 || r.PostForm.Get("review") != "on" {
		h.writeError(w, r, 0, "workflow.connect", control.ErrInvalid)
		return
	}
	project, err := cf.Parse(r.PostForm, repo.ID)
	if err != nil {
		h.writeError(w, r, 0, "workflow.connect", control.ErrProject)
		return
	}
	q, err := h.Service.InstallAndDeploy(ctx, user, repo, project, r.PostForm)
	if err != nil {
		h.writeError(w, r, 0, "workflow.connect", err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/v1/repos/%s/requests/%s", repo.FullName, q.ID))
	w.WriteHeader(http.StatusAccepted)
}

func (h Actions) ManageSecrets(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()
	r.Body = http.MaxBytesReader(w, r.Body, 160<<10)
	if r.ParseForm() != nil || r.URL.RawQuery != "" || len(r.PostForm["operation"]) != 1 || len(r.PostForm["policy"]) != 1 {
		h.writeError(w, r, 0, "workflow.secret", control.ErrInvalid)
		return
	}
	err := h.Service.MutateSecret(ctx, auth.UserFromContext(ctx), auth.Repository(ctx), r.PostForm.Get("policy"), r.PostForm.Get("operation"), r.PostForm)
	if err != nil {
		h.writeError(w, r, 0, "workflow.secret", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func DownloadKit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="cloudflare-kit.zip"`)
	if err := cf.WriteKit(w); err != nil {
		return
	}
}

// CheckDeployment compares a fresh probe with the version visible to the user.
// No caller-supplied URL or token reaches the Worker.
func (h Actions) CheckDeployment(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if r.ParseForm() != nil {
		http.Error(w, "Invalid check", 400)
		return
	}
	repo := auth.Repository(ctx)
	_, p, project, err := h.Service.Project(ctx, repo.ID)
	if err != nil {
		http.Error(w, "Project unavailable", 503)
		return
	}
	if project.Account != auth.UserFromContext(ctx).CloudflareAccount {
		http.Error(w, "This project belongs to another account.", 403)
		return
	}
	if !p.Ready || p.ID != r.PostForm.Get("policy") {
		http.Error(w, "Connection changed. Refresh this page.", 409)
		return
	}
	current, err := h.Service.LatestRelease(ctx, p.ID)
	if err != nil {
		http.Error(w, "Release history unavailable", 503)
		return
	}
	if current.ID == "" || current.ID != r.PostForm.Get("release") || current.Version != r.PostForm.Get("version") {
		http.Error(w, "Recorded version changed. Refresh this page.", 409)
		return
	}
	if h.Service.CheckRelease(ctx, project, current) != nil {
		http.Error(w, "Could not verify the release, Worker version and all service checks. Review Cloudflare before restoring.", 409)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
