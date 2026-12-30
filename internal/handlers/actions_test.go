package handlers

import (
	"io/fs"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/tmpl"
	"github.com/adarsh-jaiss/launchpad/web"
	"github.com/google/go-github/v60/github"
)

func TestActionViews(t *testing.T) {
	files, err := fs.Sub(web.TemplateFS, "templates")
	if err != nil {
		t.Fatal(err)
	}
	view, err := tmpl.New(files, false)
	if err != nil {
		t.Fatal(err)
	}
	repo := gh.Repo{ID: 3, Owner: "org", Name: "web", FullName: "org/web"}
	user := &auth.ContextUser{Login: "dev", Connected: map[int64]bool{3: true}, OAuthToken: "never-render-me"}
	d := control.Definition{ID: 8, Name: "Check", Branch: "main", Head: strings.Repeat("a", 40), Path: ".github/workflows/test.yml", Manual: true,
		Inputs: []gh.WorkflowInput{{Name: "mode", Type: "choice", Options: []string{"fast", "slow"}}}}
	rr := &github.Repository{ID: &repo.ID}
	runs := []*github.WorkflowRun{{ID: github.Int64(10), RunAttempt: github.Int(2), Repository: rr, HeadRepository: rr, HeadBranch: &d.Branch,
		WorkflowID: &d.ID, HeadSHA: &d.Head, Status: github.String("completed"), Conclusion: github.String("failure"), Event: github.String("push")}}
	page := map[string]any{"User": user, "Repo": repo, "ActivePage": "repos", "Tracked": true,
		"Workflows": []*github.Workflow{{ID: &d.ID, Name: &d.Name, State: github.String("active")}}}
	check := func(name string, wants ...string) string {
		t.Helper()
		w := httptest.NewRecorder()
		view.Page(w, name, page)
		b := w.Body.String()
		for _, want := range append(wants, "</html>") {
			if !strings.Contains(b, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
		if strings.Contains(b, "never-render-me") || strings.Contains(b, "ZgotmplZ") || strings.Contains(b, "<script>evil") {
			t.Error("unsafe view")
		}
		return b
	}
	check("repo_detail", "Manage Actions")
	check("actions", "?workflow=8")
	page["Definition"], page["WorkflowID"], page["Admin"], page["Runs"], page["Endpoint"] = d, 8, true, runs, "/api/v1/repos/org/web/actions/8"
	check("actions", "Approve workflow", "/8/policy")
	page["Policy"], page["Approved"], page["Allowed"] = control.Policy{ID: "policy", Kind: "ci"}, true, true
	check("actions", "Run workflow", "Rerun all jobs", "Rerun failed jobs", "input.mode")
	runs[0].Event = github.String("workflow_dispatch")
	page["ManualRuns"] = map[int64]bool{}
	if strings.Contains(check("actions", "Run workflow"), "Rerun all jobs") {
		t.Error("external manual rerun offered")
	}
	page["ManualRuns"] = map[int64]bool{10: true}
	check("actions", "Rerun all jobs")
	page["Policy"] = control.Policy{ID: "policy", Kind: "migration"}
	plan := control.Request{ID: "test-plan", Command: control.Command{Action: "plan", Expected: "5", Target: "3", Reason: "<script>evil"}, Created: time.Now(), State: "succeeded"}
	page["Plan"], page["History"] = plan, []control.Request{plan}
	b := check("actions", "ROLLBACK org/web staging 5", "Plan rollback", "Apply staging rollback", "test-plan")
	if strings.Contains(b, "Rerun all jobs") || strings.Contains(b, "Run workflow on") {
		t.Error("generic migration controls")
	}
}
func TestStrictCommandForm(t *testing.T) {
	for _, values := range []url.Values{{"action": {"cancel", "dispatch"}}, {"input.foo": {"a", "b"}}, {"ref": {"main"}}, {"run": {"-1"}}, {"attempt": {"a"}}} {
		if _, err := parseCommand(values); err == nil {
			t.Fatal(values)
		}
	}
}
