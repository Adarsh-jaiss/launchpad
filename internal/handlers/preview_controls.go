package handlers

import (
	"net/http"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
)

func sampleDeployment(data map[string]any, repo gh.Repo) {
	data["Project"] = cf.Project{Name: "lp-102-frontend", Subdomain: "example", Cache: true, Storage: true, Services: []cf.Service{{Directory: "web", Prefix: "/", Port: 3000, Health: "/healthz"}, {Directory: "api", Prefix: "/api", Port: 8080, Health: "/readyz"}}}
	data["Policy"] = control.Policy{ID: "preview", Kind: "cloudflare", Ready: true}
	data["Head"], data["CanRun"], data["Active"], data["Endpoint"] = "a83d67f", true, "current", "/preview"
	data["History"] = []control.Request{
		{ID: "current", State: "succeeded", Created: time.Now().Add(-9 * time.Minute), Command: control.Command{Action: "deploy", Head: "a83d67f", Reason: "Ship the new billing page", PolicyID: "preview"}, Detail: "Sample release · 2 health checks passed"},
		{ID: "previous", State: "succeeded", Created: time.Now().Add(-2 * time.Hour), Command: control.Command{Action: "deploy", Head: "cedbd14", Reason: "Update sign-in and navigation", PolicyID: "preview"}, Detail: "Sample release · 2 health checks passed"},
	}
}

// Actions presents the same templates as live mode with isolated in-memory fixtures.
func (h *DevPreviewHandler) Actions(w http.ResponseWriter, r *http.Request) {
	var repo gh.Repo
	for _, sample := range mockRepos {
		if sample.Name == r.PathValue("name") && sample.Owner == r.PathValue("owner") {
			repo = sample
			break
		}
	}
	if repo.ID == 0 {
		http.NotFound(w, r)
		return
	}
	u := auth.UserFromContext(r.Context())
	data := map[string]any{"User": u, "Repo": repo, "ActivePage": "repos", "Admin": true, "Endpoint": "/preview"}
	data["Workflows"] = []*github.Workflow{
		{ID: github.Int64(1), Name: github.String("CI"), Path: github.String(".github/workflows/ci.yml"), State: github.String("active")},
		{ID: github.Int64(2), Name: github.String("Staging database rollback"), Path: github.String(".github/workflows/staging-rollback.yml"), State: github.String("active")},
	}
	if id := r.URL.Query().Get("workflow"); id == "1" || id == "2" {
		d := control.Definition{ID: 1, Branch: "main", Name: "CI", Path: ".github/workflows/ci.yml", Head: "a83d67f", Manual: true, Inputs: []gh.WorkflowInput{{Name: "suite", Type: "choice", Options: []string{"unit", "integration", "all"}}}}
		kind := "ci"
		if id == "2" {
			kind = "migration"
			d.ID = 2
			d.Name = "Staging database rollback"
			d.Path = ".github/workflows/staging-rollback.yml"
			plan := control.Request{ID: "sample-plan", Actor: u.ID, State: "succeeded", Created: time.Now().Add(-3 * time.Minute), Command: control.Command{Action: "plan", Expected: "42", Target: "41", Reason: "Review staging downgrade"}}
			data["History"], data["Plan"] = []control.Request{plan}, plan
		} else {
			rr := &github.Repository{ID: &repo.ID}
			var runs []*github.WorkflowRun
			for _, run := range mockWorkflowRuns[:3] {
				runs = append(runs, &github.WorkflowRun{ID: github.Int64(run.ID), WorkflowID: &d.ID, HeadSHA: &d.Head, HeadBranch: &d.Branch, Repository: rr, HeadRepository: rr, RunNumber: github.Int(run.RunNumber), RunAttempt: github.Int(1), DisplayTitle: github.String(run.DisplayTitle), Status: github.String(run.Status), Conclusion: github.String(run.Conclusion), Event: github.String("push")})
			}
			data["Runs"] = runs
		}
		data["Definition"], data["WorkflowID"], data["Approved"], data["Allowed"], data["Policy"] = d, d.ID, true, true, control.Policy{ID: "preview", Kind: kind}
	}
	renderer.Page(w, "actions", data)
}
