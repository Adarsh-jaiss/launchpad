package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
)

// Work reclaims reads, never writes. A crash after claiming a send is ambiguous.
func (s Service) Work(ctx context.Context) {
	for ctx.Err() == nil {
		err := s.step(ctx)
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("Actions queue unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (s Service) step(ctx context.Context) error {
	q, err := s.one(ctx, `WITH due AS (
  SELECT id,state FROM action_requests WHERE state IN ('queued','sending','accepted','running')
  AND check_at<=now() ORDER BY check_at LIMIT 1 FOR UPDATE SKIP LOCKED
 ) UPDATE action_requests a SET check_at=now()+interval '2 minutes',
 state=CASE due.state WHEN 'queued' THEN 'sending' WHEN 'sending' THEN 'unknown' ELSE due.state END,
 detail=CASE WHEN due.state='sending' THEN 'Interrupted send. Inspect GitHub before recovery.' ELSE a.detail END
 FROM due WHERE a.id=due.id RETURNING `+fields)
	if err != nil || q.State == "unknown" {
		return err
	}
	pass, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	state, detail := s.process(pass, &q)
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = s.DB.Exec(finish, `UPDATE action_requests SET state=$2, detail=$3,github_run_id=$4,attempt=$5,
 updated_at=now(),check_at=now()+interval '20 seconds' WHERE id=$1 AND state=$6`, q.ID, state, detail, q.RunID, q.Attempt, q.State)
	if err != nil {
		slog.Error("cannot record GitHub outcome", "request_id", q.ID)
	}
	return err
}

func (s Service) process(ctx context.Context, q *Request) (string, string) {
	sending := q.State == "sending"
	unavailable := func() (string, string) {
		if sending {
			return "denied", "Could not verify connection, session or permissions. Nothing sent."
		}
		if time.Since(q.Created) > 24*time.Hour {
			return "unknown", "Unable to verify GitHub outcome."
		}
		return q.State, "Waiting for GitHub access to verify the run."
	}
	if sending && time.Since(q.Created) > 5*time.Minute {
		return "failed", "Request expired before sending."
	}
	var encrypted, role, account string
	err := s.DB.QueryRow(ctx, `SELECT u.oauth_token,b.role,coalesce(u.cloudflare_account,'') FROM users u
 JOIN role_bindings b ON b.github_user_id=u.id JOIN tracked_repos t ON t.user_id=u.id
 WHERE u.id=$1 AND t.id=$2 AND t.github_repo_id=$3 AND EXISTS
 (SELECT FROM sessions WHERE user_id=u.id AND expires_at>now())`, q.Actor, q.Connection, q.RepoID).Scan(&encrypted, &role, &account)
	if err != nil {
		return unavailable()
	}
	if sending && q.Command.CloudAction() && account == "" {
		return "denied", "Cloudflare is disabled. Nothing sent."
	}
	token, err := auth.DecryptToken(encrypted, s.Key)
	if err != nil {
		return unavailable()
	}
	c := s.Client(ctx, token)
	raw, _, err := c.Repositories.GetByID(ctx, q.RepoID)
	if err != nil || raw.GetID() != q.RepoID || !raw.GetPermissions()["pull"] {
		return unavailable()
	}
	repo := gh.RepoFromGitHub(raw)
	if sending {
		d, planID, err := s.preflight(ctx, c, repo, role, account, *q)
		if err != nil {
			return "denied", "Authorization, workflow, run or plan could not be revalidated. Nothing sent."
		}
		return send(ctx, c, repo, d, q, planID)
	}
	run, _, err := c.Actions.GetWorkflowRunAttempt(ctx, repo.Owner, repo.Name, q.RunID, q.Attempt, nil)
	if err != nil {
		return unavailable()
	}
	state, detail := observe(*q, run)
	if state == "succeeded" && q.Command.CloudAction() {
		return s.confirmCloud(ctx, *q)
	}
	return state, detail
}

// send is the only mutation boundary. Keep ambiguous outcomes locked.
func send(ctx context.Context, c *github.Client, r gh.Repo, d Definition, q *Request, planID int64) (string, string) {
	var resp *github.Response
	var err error
	switch q.Command.Action {
	case "rerun":
		resp, err = c.Actions.RerunWorkflowByID(ctx, r.Owner, r.Name, q.RunID)
	case "failed":
		resp, err = c.Actions.RerunFailedJobsByID(ctx, r.Owner, r.Name, q.RunID)
	case "cancel":
		resp, err = c.Actions.CancelWorkflowRunByID(ctx, r.Owner, r.Name, q.RunID)
		var accepted *github.AcceptedError
		if errors.As(err, &accepted) && resp != nil && resp.StatusCode == 202 {
			err = nil
		}
	case "dispatch", "plan", "apply", "deploy", "restore":
		path := fmt.Sprintf("repos/%s/%s/actions/workflows/%d/dispatches", r.Owner, r.Name, d.ID)
		req, e := c.NewRequest("POST", path, q.dispatchBody(d, planID))
		if e != nil {
			return "failed", "Could not prepare GitHub request."
		}
		req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
		var result struct {
			ID int64 `json:"workflow_run_id"`
		}
		resp, err = c.Do(ctx, req, &result)
		if err == nil && result.ID > 0 {
			q.RunID = result.ID
			q.Attempt = 1
		}
	default:
		return "denied", "Invalid action."
	}
	if err != nil && resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408 {
		return "failed", fmt.Sprintf("GitHub rejected this request (HTTP %d).", resp.StatusCode)
	}
	if err != nil || q.RunID <= 0 {
		return "unknown", "Acceptance uncertain. Check GitHub before recovery."
	}
	if q.Command.Action == "rerun" || q.Command.Action == "failed" {
		q.Attempt++
	}
	return "accepted", "Waiting for GitHub to confirm the result."
}

func matchesRun(q Request, r *github.WorkflowRun) bool {
	if r.GetID() != q.RunID || r.GetRepository().GetID() != q.RepoID || r.GetWorkflowID() != q.WorkflowID || r.GetRunAttempt() != q.Attempt {
		return false
	}
	switch q.Command.Action {
	case "cancel":
		return true
	case "rerun", "failed":
		return r.GetHeadSHA() == q.Command.Head && r.GetTriggeringActor().GetID() == q.Actor
	default:
		return r.GetEvent() == "workflow_dispatch" && r.GetHeadSHA() == q.Command.Head && r.GetActor().GetID() == q.Actor
	}
}

func observe(q Request, r *github.WorkflowRun) (string, string) {
	if !matchesRun(q, r) {
		return "unknown", "GitHub identity or revision mismatch. Inspect the run."
	}
	if r.GetStatus() != "completed" {
		if time.Since(q.Created) > 7*24*time.Hour {
			return "unknown", "Run did not finish within seven days."
		}
		if r.GetStatus() == "in_progress" {
			return "running", "GitHub is running the workflow."
		}
		return "accepted", "Waiting for GitHub."
	}
	if q.Command.Action == "cancel" {
		if r.GetConclusion() == "cancelled" {
			return "succeeded", "GitHub confirmed cancellation."
		}
		return "failed", "Workflow finished without cancellation."
	}
	switch r.GetConclusion() {
	case "success":
		return "succeeded", "GitHub reported success."
	case "cancelled":
		return "cancelled", "GitHub reported cancellation."
	case "":
		return "unknown", "Missing GitHub conclusion."
	default:
		return "failed", "GitHub did not report success."
	}
}
