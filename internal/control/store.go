package control

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/database"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Service struct {
	Edge   cf.Client
	DB     database.Pool
	Key    []byte
	Client func(context.Context, string) *github.Client
}

func (s Service) policy(ctx context.Context, repo, wf int64) (Policy, error) {
	var p Policy
	err := s.DB.QueryRow(ctx, `SELECT id::text,kind,full_name,branch,path,blob FROM workflow_policies
 WHERE repo_id=$1 AND workflow_id=$2 AND revoked_at IS NULL`, repo, wf).Scan(&p.ID, &p.Kind, &p.FullName, &p.Branch, &p.Path, &p.Blob)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	return p, err
}

func (s Service) ChangePolicy(ctx context.Context, u *auth.ContextUser, r gh.Repo, wf int64, kind, reviewedHead, blob, previous string) error {
	if !u.Connected[r.ID] || !r.Admin || u.Role != "admin" || wf <= 0 {
		return ErrDenied
	}
	if kind == "cloudflare" {
		return ErrInvalid
	}
	if kind == "revoke" {
		if !uuid.MatchString(previous) {
			return ErrInvalid
		}
		tag, err := s.DB.Exec(ctx, `UPDATE workflow_policies SET revoked_by=$1,revoked_at=now()
  WHERE id=$2 AND repo_id=$3 AND workflow_id=$4 AND revoked_at IS NULL
 AND (kind!='cloudflare' OR (project->>'account'=$5 AND $5<>'' AND NOT EXISTS(
 SELECT FROM action_requests WHERE policy_id=$2 AND state IN ('queued','sending','accepted','running','unknown'))))`, u.ID, previous, r.ID, wf, u.CloudflareAccount)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrStale
		}
		return err
	}
	d, err := Inspect(ctx, s.Client(ctx, u.OAuthToken), r, wf)
	if err != nil {
		return err
	}
	if d.Head != reviewedHead || d.Blob != blob {
		return ErrStale
	}
	if !d.Allows(kind) {
		return ErrInvalid
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO workflow_policies(repo_id,workflow_id,full_name,branch,path,blob,kind,approved_by)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, r.ID, wf, d.FullName, d.Branch, d.Path, d.Blob, kind, u.ID)
	return conflict(err)
}

func conflict(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrConflict
	}
	return err
}

const fields = `a.id::text,a.actor_id,a.repo_id,a.workflow_id,a.connection_id,a.command,a.state,a.detail,a.github_run_id,a.attempt,a.created_at`

func (s Service) one(ctx context.Context, query string, args ...any) (Request, error) {
	var q Request
	err := s.DB.QueryRow(ctx, query, args...).Scan(&q.ID, &q.Actor, &q.RepoID, &q.WorkflowID, &q.Connection, &q.Command, &q.State, &q.Detail, &q.RunID, &q.Attempt, &q.Created)
	return q, err
}

func (s Service) Status(ctx context.Context, repo int64, id string) (Request, error) {
	if !uuid.MatchString(id) {
		return Request{}, ErrInvalid
	}
	q, err := s.one(ctx, "SELECT "+fields+" FROM action_requests a WHERE repo_id=$1 AND id=$2", repo, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return q, ErrStale
	}
	return q, err
}

func (s Service) History(ctx context.Context, repo, wf int64) ([]Request, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+fields+" FROM action_requests a WHERE repo_id=$1 AND workflow_id=$2 AND action NOT IN ('deploy','restore') ORDER BY created_at DESC LIMIT 20", repo, wf)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Request])
}

// ManualRuns returns dispatches submitted under this policy. A run started
// elsewhere may have used inputs that were never reviewed in Launchpad.
func (s Service) ManualRuns(ctx context.Context, repo int64, policy string, ids []int64) (map[int64]bool, error) {
	known := map[int64]bool{}
	if len(ids) == 0 {
		return known, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT github_run_id FROM action_requests WHERE repo_id=$1 AND policy_id=$2
 AND github_run_id=ANY($3::bigint[]) AND action='dispatch' AND state IN ('succeeded','failed','cancelled')`, repo, policy, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		known[id] = true
	}
	return known, rows.Err()
}

func (s Service) Review(ctx context.Context, c *github.Client, r gh.Repo, wf int64) (Definition, Policy, error) {
	p, err := s.policy(ctx, r.ID, wf)
	if err != nil {
		return Definition{}, p, err
	}
	d, err := Inspect(ctx, c, r, wf)
	return d, p, err
}

func (s Service) replay(ctx context.Context, q Request, key string) (Request, error) {
	old, err := s.one(ctx, "SELECT "+fields+" FROM action_requests a WHERE actor_id=$1 AND repo_id=$2 AND client_key=$3", q.Actor, q.RepoID, key)
	if err == nil && (old.WorkflowID != q.WorkflowID || !reflect.DeepEqual(old.Command, q.Command)) {
		return Request{}, ErrConflict
	}
	return old, err
}

// Submit persists a complete job and audit event in one statement. Parallel
// submissions race only on unique indexes, never on an in-memory lock.
func (s Service) Submit(ctx context.Context, u *auth.ContextUser, r gh.Repo, wf int64, cmd Command, key string) (Request, error) {
	q := Request{Actor: u.ID, RepoID: r.ID, WorkflowID: wf, Command: cmd}
	if cmd.CloudAction() && !u.CloudflareEnabled() {
		return q, ErrDenied
	}
	if !u.Connected[r.ID] || !r.Push || r.Archived || u.Role == "viewer" {
		return q, ErrDenied
	}
	if !keyPattern.MatchString(key) || wf <= 0 || !uuid.MatchString(cmd.PolicyID) {
		return q, ErrInvalid
	}
	if old, err := s.replay(ctx, q, key); !errors.Is(err, pgx.ErrNoRows) {
		return old, err
	}
	err := s.DB.QueryRow(ctx, `SELECT id FROM tracked_repos WHERE user_id=$1 AND github_repo_id=$2`, u.ID, r.ID).Scan(&q.Connection)
	if errors.Is(err, pgx.ErrNoRows) {
		return q, ErrDenied
	}
	if err != nil {
		return q, err
	}
	client := s.Client(ctx, u.OAuthToken)
	if _, _, err = s.preflight(ctx, client, r, u.Role, u.CloudflareAccount, q); err != nil {
		return q, err
	}
	var plan any
	if cmd.Action == "apply" {
		plan = cmd.PlanID
	}
	q, err = s.one(ctx, `INSERT INTO action_requests AS a
 (actor_id,repo_id,workflow_id,connection_id,client_key,action,head_sha,command,policy_id,plan_id,github_run_id,attempt)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,id,$10,$11,$12 FROM workflow_policies
 WHERE id=$9 AND revoked_at IS NULL RETURNING `+fields, u.ID, r.ID, wf, q.Connection, key, cmd.Action, cmd.Head, cmd, cmd.PolicyID, plan, cmd.RunID, cmd.Attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return q, ErrStale
	}
	if errors.Is(conflict(err), ErrConflict) {
		old, e := s.replay(ctx, Request{Actor: u.ID, RepoID: r.ID, WorkflowID: wf, Command: cmd}, key)
		if errors.Is(e, pgx.ErrNoRows) {
			return q, ErrConflict
		}
		return old, e
	}
	return q, err
}

func (s Service) preflight(ctx context.Context, c *github.Client, r gh.Repo, role, account string, q Request) (Definition, int64, error) {
	var d Definition
	p, err := s.policy(ctx, r.ID, q.WorkflowID)
	if err != nil {
		return d, 0, err
	}
	if !CanRun(role, p.Kind, r) || (p.Kind == "cloudflare" && account == "") {
		return d, 0, ErrDenied
	}
	d, err = Inspect(ctx, c, r, q.WorkflowID)
	if err != nil {
		return d, 0, err
	}
	cmd := q.Command
	if err = cmd.Validate(d, p); err != nil {
		return d, 0, err
	}
	if p.Kind == "cloudflare" {
		err = s.prepareCloud(ctx, c, r, &d, q, account)
		return d, 0, err
	}
	if cmd.Action == "apply" {
		plan, err := s.Status(ctx, r.ID, cmd.PlanID)
		if err != nil {
			return d, 0, err
		}
		if !q.PlanMatches(plan, time.Now()) {
			return d, 0, ErrStale
		}
		run, _, err := c.Actions.GetWorkflowRunByID(ctx, r.Owner, r.Name, plan.RunID)
		if err != nil {
			return d, 0, err
		}
		if !matchesRun(plan, run) || run.GetStatus() != "completed" || run.GetConclusion() != "success" {
			return d, 0, ErrStale
		}
		return d, plan.RunID, nil
	}
	if cmd.RunID != 0 {
		run, _, err := c.Actions.GetWorkflowRunByID(ctx, r.Owner, r.Name, cmd.RunID)
		if err != nil {
			return d, 0, err
		}
		if run.GetID() != cmd.RunID || run.GetRunAttempt() != cmd.Attempt || !d.CanTarget(run, r.ID, cmd.Action) {
			return d, 0, ErrStale
		}
		// A manual run may have been started externally with very different inputs.
		if run.GetEvent() == "workflow_dispatch" && cmd.Action != "cancel" {
			known, err := s.ManualRuns(ctx, r.ID, p.ID, []int64{cmd.RunID})
			if err != nil {
				return d, 0, err
			}
			if !known[cmd.RunID] {
				return d, 0, ErrDenied
			}
		}
	}
	return d, 0, nil
}

func (s Service) AuditDenial(ctx context.Context, actor, repo, wf int64, action string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO audit_logs(actor_id,action,target,outcome) VALUES($1,$2,$3,'denied')`, actor, action, fmt.Sprintf("%d/%d", repo, wf))
	return err
}
