package control

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
)

const (
	head     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	blob     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	policyID = "accaaaaa-eeee-dddd-cccc-000000000001"
	planID   = "accaaaaa-eeee-dddd-cccc-000000000002"
)

func fixture() (Definition, Policy, gh.Repo) {
	d := Definition{ID: 11, Name: "Build", Branch: "main", FullName: "org/app", Head: head, Blob: blob, Path: ".github/workflows/build.yml", Manual: true}
	p := Policy{ID: policyID, Kind: "ci", FullName: d.FullName, Branch: d.Branch, Path: d.Path, Blob: d.Blob}
	return d, p, gh.Repo{ID: 3, Name: "app", Owner: "org", FullName: d.FullName, DefaultBranch: "main", Push: true}
}

func TestRoleInputAndRevisionChecks(t *testing.T) {
	d, p, r := fixture()
	for _, tc := range []struct {
		role, kind string
		want       bool
	}{
		{"viewer", "ci", false}, {"developer", "ci", true}, {"developer", "migration", false}, {"developer", "restricted", false},
		{"production_operator", "migration", true}, {"admin", "migration", true}, {"admin", "other", false}, {"", "ci", false},
	} {
		if CanRun(tc.role, tc.kind, r) != tc.want {
			t.Fatal(tc)
		}
	}
	r.Archived = true
	if CanRun("admin", "ci", r) || CanRun("admin", "ci", gh.Repo{}) {
		t.Fatal("bypassed GitHub permissions")
	}
	d.Inputs = []gh.WorkflowInput{{Name: "mode", Type: "choice", Options: []string{"basic", "full"}}, {Name: "cache", Type: "boolean"}}
	cmd := Command{PolicyID: p.ID, Head: d.Head, Action: "dispatch", Inputs: map[string]string{"mode": "basic", "cache": "false"}, Reason: "PR check"}
	if err := cmd.Validate(d, p); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]string{nil, {"mode": "full", "cache": "yes"}, {"mode": "basic", "cache": "false", "extra": "1"}, {"mode": "$(id)", "cache": "true"}} {
		cmd.Inputs = bad
		if cmd.Validate(d, p) == nil {
			t.Fatal("unsafe inputs accepted")
		}
	}
	cmd.Action = "rerun"
	cmd.Inputs = nil
	cmd.RunID = 3
	cmd.Attempt = 1
	d.Blob = head
	if !errors.Is(cmd.Validate(d, p), ErrStale) {
		t.Fatal("changed file allowed")
	}
	d.Blob = blob
	d.Inputs[0].Type = "string"
	if d.Allows("ci") {
		t.Fatal("free-form input approved")
	}
}

func TestRollbackContract(t *testing.T) {
	body, err := os.ReadFile("../../examples/staging-rollback.yml")
	if err != nil {
		t.Fatal(err)
	}
	d, p, _ := fixture()
	d.Inputs, d.Manual, err = gh.DispatchInputs(body)
	if err != nil {
		t.Fatal(err)
	}
	d.StagingOnly = stagingOnly(body)
	if stagingOnly([]byte(strings.Replace(string(body), "environment: staging-database", "environment: production", 1))) || stagingOnly([]byte(strings.Replace(string(body), "on:\n", "on:\n  push:\n", 1))) {
		t.Fatal("unsafe migration environment or trigger")
	}
	if !d.Migration() || d.Allows("ci") || d.Allows("restricted") {
		t.Fatal("wrong classification", d.Inputs)
	}
	p.Kind = "migration"
	cmd := Command{PolicyID: p.ID, Head: d.Head, Action: "plan", Reason: "test issue", Expected: "42", Target: "41"}
	if err = cmd.Validate(d, p); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	plan := Request{ID: planID, RepoID: 3, Actor: 8, WorkflowID: 11, Connection: 1, Command: cmd, RunID: 99, Attempt: 1, State: "succeeded", Created: now}
	q := plan
	q.Command.Action = "apply"
	q.Command.PlanID = planID
	if q.Command.Validate(d, p) == nil {
		t.Fatal("missing confirmation accepted")
	}
	q.Command.Confirm = "ROLLBACK org/app staging 42 -> 41"
	if err = q.Command.Validate(d, p); err != nil || !q.PlanMatches(plan, now) {
		t.Fatal(err)
	}
	if q.PlanMatches(plan, now.Add(31*time.Minute)) {
		t.Fatal("expired plan")
	}
	for _, alter := range []func(*Request){
		func(r *Request) { r.Actor++ }, func(r *Request) { r.Connection++ }, func(r *Request) { r.WorkflowID++ }, func(r *Request) { r.RepoID++ },
		func(r *Request) { r.Command.Target = "40" }, func(r *Request) { r.Command.PolicyID = planID }, func(r *Request) { r.Command.Head = blob },
		func(r *Request) { r.Attempt++ }, func(r *Request) { r.State = "accepted" },
	} {
		other := plan
		alter(&other)
		if q.PlanMatches(other, now) {
			t.Fatal("mismatched plan used")
		}
	}
	for _, action := range []string{"rerun", "dispatch", "failed", "cancel"} {
		cmd.Action = action
		if cmd.Validate(d, p) == nil {
			t.Fatal(action)
		}
	}
	cmd.Action = "plan"
	for _, target := range []string{"42", "55", "-1", "1;echo", "00", ""} {
		cmd.Target = target
		if cmd.Validate(d, p) == nil {
			t.Fatal(target)
		}
	}
	inputs := q.dispatchBody(d, 99)["inputs"].(map[string]string)
	if len(inputs) != 6 || inputs["plan_run_id"] != "99" || inputs["expected_sha"] != head || inputs["operation"] != "apply" {
		t.Fatal(inputs)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(r *http.Request, code int, body string) (*http.Response, error) {
	return &http.Response{Request: r, Header: http.Header{}, StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestInspectPinnedFile(t *testing.T) {
	d, _, repo := fixture()
	c := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/repos/org/app/actions/workflows/11":
			return response(r, 200, `{"name":"Build","id":11,"state":"active","path":".github/workflows/build.yml"}`)
		case "/repos/org/app/branches/main":
			return response(r, 200, fmt.Sprintf(`{"name":"main","commit":{"sha":"%s"}}`, head))
		case "/repos/org/app/contents/.github/workflows/build.yml":
			if r.URL.Query().Get("ref") != head {
				t.Fatal("unversioned read")
			}
			return response(r, 200, fmt.Sprintf(`{"type":"file","path":".github/workflows/build.yml","sha":"%s","encoding":"base64","content":"%s"}`, blob, base64.StdEncoding.EncodeToString([]byte("on: workflow_dispatch"))))
		}
		t.Fatal(r.URL)
		return nil, nil
	})})
	got, err := Inspect(t.Context(), c, repo, d.ID)
	if err != nil || !got.Manual || got.Blob != blob || got.Head != head {
		t.Fatal(got, err)
	}
}
func TestGitHubMutationResults(t *testing.T) {
	d, _, repo := fixture()
	for _, tc := range []struct {
		action, path string
		code         int
		body, state  string
		attempt      int
	}{
		{"dispatch", "workflows/11/dispatches", 200, `{"workflow_run_id":73}`, "accepted", 1},
		{"dispatch", "workflows/11/dispatches", 204, "", "unknown", 0},
		{"dispatch", "workflows/11/dispatches", 422, "{}", "failed", 0},
		{"dispatch", "workflows/11/dispatches", 503, "{}", "unknown", 0},
		{"dispatch", "workflows/11/dispatches", 0, "", "unknown", 0},
		{"cancel", "runs/73/cancel", 202, "", "accepted", 1},
		{"failed", "runs/73/rerun-failed-jobs", 201, "{}", "accepted", 2},
		{"rerun", "runs/73/rerun", 201, "{}", "accepted", 2},
	} {
		calls := 0
		c := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "POST" || r.URL.Path != "/repos/org/app/actions/"+tc.path {
				t.Fatal(r.URL)
			}
			if tc.action == "dispatch" {
				var payload map[string]any
				if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["ref"] != "main" || r.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
					t.Fatal("bad dispatch")
				}
			}
			if tc.code == 0 {
				return nil, errors.New("timeout")
			}
			return response(r, tc.code, tc.body)
		})})
		q := Request{Command: Command{Action: tc.action}}
		if tc.action != "dispatch" {
			q.RunID = 73
			q.Attempt = 1
		}
		state, _ := send(t.Context(), c, repo, d, &q, 0)
		if calls != 1 || state != tc.state || q.Attempt != tc.attempt || state == "accepted" && q.RunID != 73 {
			t.Errorf("%v got %s %+v", tc, state, q)
		}
	}
}
func TestTargetAndObservation(t *testing.T) {
	d, _, repo := fixture()
	rr := &github.Repository{ID: &repo.ID}
	run := &github.WorkflowRun{ID: github.Int64(91), Repository: rr, HeadRepository: rr, WorkflowID: &d.ID, HeadSHA: &d.Head, HeadBranch: &d.Branch,
		RunAttempt: github.Int(2), Event: github.String("push"), Status: github.String("completed"), Conclusion: github.String("failure")}
	if !d.CanTarget(run, 3, "failed") || d.CanTarget(run, 3, "cancel") || d.CanTarget(run, 1, "rerun") {
		t.Fatal("invalid target")
	}
	run.Event = github.String("pull_request")
	if d.CanTarget(run, 3, "rerun") {
		t.Fatal("PR rerun")
	}
	q := Request{RepoID: 3, WorkflowID: 11, RunID: 91, Attempt: 2, Created: time.Now(), Command: Command{Action: "cancel"}}
	if state, _ := observe(q, run); state != "failed" {
		t.Fatal(state)
	}
	run.Status = github.String("in_progress")
	if state, _ := observe(q, run); state != "running" {
		t.Fatal(state)
	}
	run.Status = github.String("completed")
	run.Conclusion = github.String("cancelled")
	if state, _ := observe(q, run); state != "succeeded" {
		t.Fatal(state)
	}
	q.Attempt++
	if state, _ := observe(q, run); state != "unknown" {
		t.Fatal(state)
	}
}
