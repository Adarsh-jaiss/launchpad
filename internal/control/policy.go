// Package control authorizes GitHub Actions operations on connected repositories.
package control

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"gopkg.in/yaml.v3"
)

var (
	ErrDenied   = errors.New("connect this repository and check your GitHub and Launchpad permissions")
	ErrStale    = errors.New("workflow, branch, run or plan changed. Refresh and review again")
	ErrConflict = errors.New("conflicting operation, used plan or idempotency key")
	ErrInvalid  = errors.New("invalid action, confirmation or workflow inputs")
	uuid        = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	safeValue   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	version     = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})$`)
	keyPattern  = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,100}$`)
	sha         = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type Definition struct {
	Cloudflare                               bool
	Project                                  cf.Project
	Restore                                  *cf.Restore
	StagingOnly                              bool
	ID                                       int64
	Name, Path, Branch, Head, Blob, FullName string
	Manual                                   bool
	Inputs                                   []gh.WorkflowInput
}

// Inspect reads YAML at the exact head that the operator is reviewing.
func Inspect(ctx context.Context, c *github.Client, r gh.Repo, id int64) (Definition, error) {
	var d Definition
	if id <= 0 || r.DefaultBranch == "" || r.Archived {
		return d, ErrInvalid
	}
	wf, _, err := c.Actions.GetWorkflowByID(ctx, r.Owner, r.Name, id)
	if err != nil {
		return d, err
	}
	path := wf.GetPath()
	if wf.GetID() != id || wf.GetState() != "active" || !strings.HasPrefix(path, ".github/workflows/") || strings.Contains(path, "..") {
		return d, ErrStale
	}
	branch, _, err := c.Repositories.GetBranch(ctx, r.Owner, r.Name, r.DefaultBranch, 0)
	if err != nil {
		return d, err
	}
	head := branch.GetCommit().GetSHA()
	if !sha.MatchString(head) || branch.GetName() != r.DefaultBranch {
		return d, ErrStale
	}
	file, _, _, err := c.Repositories.GetContents(ctx, r.Owner, r.Name, path, &github.RepositoryContentGetOptions{Ref: head})
	if err != nil {
		return d, err
	}
	if file.GetType() != "file" || file.GetPath() != path || !sha.MatchString(file.GetSHA()) || file.Content == nil {
		return d, ErrStale
	}
	body, err := file.GetContent()
	if err != nil {
		return d, err
	}
	inputs, manual, err := gh.DispatchInputs([]byte(body))
	if err != nil {
		return d, ErrInvalid
	}
	staging := branch.GetProtected() && stagingOnly([]byte(body))
	return Definition{Cloudflare: branch.GetProtected() && path == cf.Workflow && body == cf.WorkflowSource(), StagingOnly: staging, ID: id, Name: wf.GetName(), Path: path, Branch: r.DefaultBranch, Head: head, Blob: file.GetSHA(), FullName: r.FullName, Manual: manual, Inputs: inputs}, nil
}

// Limit the migration path to manual runs with an explicit, fixed GitHub
// environment on every job. Review of the actual migration code is still required.
func stagingOnly(body []byte) bool {
	var wf struct {
		On   map[string]yaml.Node `yaml:"on"`
		Jobs map[string]struct {
			Environment string `yaml:"environment"`
		} `yaml:"jobs"`
	}
	if yaml.Unmarshal(body, &wf) != nil || len(wf.On) != 1 || len(wf.Jobs) == 0 {
		return false
	}
	if _, ok := wf.On["workflow_dispatch"]; !ok {
		return false
	}
	for _, job := range wf.Jobs {
		if job.Environment != "staging-database" {
			return false
		}
	}
	return true
}

type Policy struct {
	Ready                                  bool
	ID, Kind, FullName, Branch, Path, Blob string
}

func (p Policy) Matches(d Definition) bool {
	return p.ID != "" && p.FullName == d.FullName && p.Branch == d.Branch && p.Path == d.Path && p.Blob == d.Blob && d.Allows(p.Kind)
}

func (d Definition) Migration() bool {
	required := []string{"expected_sha", "expected_version", "operation", "plan_run_id", "request_id", "target_version"}
	if !d.StagingOnly || !d.Manual || len(d.Inputs) != len(required) {
		return false
	}
	for i, in := range d.Inputs {
		if in.Name != required[i] || !in.Required {
			return false
		}
		if in.Name == "operation" {
			if in.Type != "choice" || !slices.Equal(in.Options, []string{"plan", "apply"}) {
				return false
			}
		} else if in.Type != "string" {
			return false
		}
	}
	return true
}

func (d Definition) Allows(kind string) bool {
	if kind == "cloudflare" {
		return d.Cloudflare
	}
	if d.Path == cf.Workflow {
		return false
	}
	if kind == "migration" {
		return d.Migration()
	}
	if kind != "ci" && kind != "restricted" {
		return false
	}
	// Never offer generic replay for migration contracts, including malformed variants.
	for _, in := range d.Inputs {
		if !safeValue.MatchString(in.Name) || slices.Contains([]string{"operation", "target_version", "expected_version", "plan_run_id"}, in.Name) {
			return false
		}
		switch in.Type {
		case "boolean":
			if in.Default != "" && in.Default != "true" && in.Default != "false" {
				return false
			}
		case "choice":
			if len(in.Options) == 0 || (in.Default != "" && !slices.Contains(in.Options, in.Default)) {
				return false
			}
			for _, v := range in.Options {
				if !safeValue.MatchString(v) || strings.Contains(v, "..") {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func CanRun(role, kind string, r gh.Repo) bool {
	if !r.Push || r.Archived {
		return false
	}
	switch kind {
	case "ci":
		return role == "developer" || role == "admin" || role == "production_operator"
	case "restricted", "migration", "cloudflare":
		return role == "admin" || role == "production_operator"
	}
	return false
}

type Command struct {
	Action, PolicyID, Head, Reason, Expected, Target, PlanID, Confirm string
	RunID                                                             int64
	Attempt                                                           int
	Inputs                                                            map[string]string
}

func (c Command) CloudAction() bool { return c.Action == "deploy" || c.Action == "restore" }

func (c Command) Validate(d Definition, p Policy) error {
	if !p.Matches(d) || p.ID != c.PolicyID || c.Head != d.Head {
		return ErrStale
	}
	if len(strings.TrimSpace(c.Reason)) < 3 || len(c.Reason) > 240 || strings.ContainsAny(c.Reason, "\x00\n\r") {
		return ErrInvalid
	}
	if p.Kind == "cloudflare" {
		if c.RunID != 0 || c.Attempt != 0 || len(c.Inputs) > 0 || c.PlanID != "" {
			return ErrInvalid
		}
		if c.Action == "deploy" && c.Expected == "" && c.Target == "" && c.Confirm == "" {
			return nil
		}
		if c.Action == "restore" && uuid.MatchString(c.Expected) && uuid.MatchString(c.Target) && c.Expected != c.Target && c.Confirm != "" {
			return nil
		}
		return ErrInvalid
	}
	if p.Kind == "migration" {
		if (c.Action != "plan" && c.Action != "apply") || c.RunID != 0 || c.Attempt != 0 || len(c.Inputs) != 0 || !version.MatchString(c.Expected) || !version.MatchString(c.Target) {
			return ErrInvalid
		}
		from, _ := strconv.ParseInt(c.Expected, 10, 64)
		to, _ := strconv.ParseInt(c.Target, 10, 64)
		if from <= to {
			return ErrInvalid
		}
		if c.Action == "apply" {
			if !uuid.MatchString(c.PlanID) || c.Confirm != "ROLLBACK "+d.FullName+" staging "+c.Expected+" -> "+c.Target {
				return ErrInvalid
			}
		} else if c.PlanID != "" || c.Confirm != "" {
			return ErrInvalid
		}
		return nil
	}
	if c.PlanID != "" || c.Confirm != "" || c.Expected != "" || c.Target != "" {
		return ErrInvalid
	}
	switch c.Action {
	case "dispatch":
		if !d.Manual || c.RunID != 0 || c.Attempt != 0 || len(c.Inputs) != len(d.Inputs) {
			return ErrInvalid
		}
		for _, in := range d.Inputs {
			v, ok := c.Inputs[in.Name]
			if !ok || (in.Type == "boolean" && v != "true" && v != "false") || (in.Type == "choice" && !slices.Contains(in.Options, v)) {
				return ErrInvalid
			}
		}
	case "cancel", "rerun", "failed":
		if c.RunID <= 0 || c.Attempt <= 0 || len(c.Inputs) != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

// CanTarget excludes pull requests, forks, other branches and stale attempts.
func (d Definition) CanTarget(r *github.WorkflowRun, repoID int64, action string) bool {
	if r.GetRepository().GetID() != repoID || r.GetWorkflowID() != d.ID || r.GetHeadBranch() != d.Branch || r.GetHeadRepository().GetID() != repoID {
		return false
	}
	if r.GetHeadSHA() != d.Head || !slices.Contains([]string{"push", "workflow_dispatch"}, r.GetEvent()) {
		return false
	}
	if action == "cancel" {
		return slices.Contains([]string{"waiting", "pending", "queued", "requested", "in_progress"}, r.GetStatus())
	}
	if r.GetStatus() != "completed" {
		return false
	}
	return action == "rerun" || action == "failed" && r.GetConclusion() == "failure"
}

type Request struct {
	ID                                    string `json:"request_id"`
	Actor, RepoID, WorkflowID, Connection int64
	Command                               Command
	State, Detail                         string
	RunID                                 int64
	Attempt                               int
	Created                               time.Time
}

func (q Request) PlanMatches(plan Request, now time.Time) bool {
	return plan.ID == q.Command.PlanID && plan.Command.Action == "plan" && plan.State == "succeeded" && plan.RunID > 0 && plan.Attempt == 1 &&
		plan.Actor == q.Actor && plan.RepoID == q.RepoID && plan.Connection == q.Connection && plan.WorkflowID == q.WorkflowID &&
		plan.Command.PolicyID == q.Command.PolicyID && plan.Command.Head == q.Command.Head && plan.Command.Expected == q.Command.Expected &&
		plan.Command.Target == q.Command.Target && now.Before(plan.Created.Add(30*time.Minute))
}

func (q Request) dispatchBody(d Definition, planID int64) map[string]any {
	inputs := q.Command.Inputs
	if q.Command.Action == "deploy" || q.Command.Action == "restore" {
		inputs = cloudInputs(q, d)
	}
	if q.Command.Action == "plan" || q.Command.Action == "apply" {
		inputs = map[string]string{"operation": q.Command.Action, "request_id": q.ID, "expected_sha": d.Head,
			"expected_version": q.Command.Expected, "target_version": q.Command.Target, "plan_run_id": fmt.Sprint(planID)}
	}
	body := map[string]any{"ref": d.Branch}
	if len(inputs) > 0 {
		body["inputs"] = inputs
	}
	return body
}
