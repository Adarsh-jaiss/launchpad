package control

import (
	"context"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/jackc/pgx/v5"
)

// Rollback is a historical action, never proof of the current schema version.
type Rollback struct {
	RepoID, WorkflowID, RunID                      int64
	Attempt                                        int
	Action, From, To, Reason, State, Detail, Actor string
	Created                                        time.Time
}

// Rollbacks scopes history to the current GitHub IDs, even after a policy is
// retired. A plan is a separate event from the request that applied it.
func (s Service) Rollbacks(ctx context.Context, u *auth.ContextUser, repoID int64) ([]Rollback, error) {
	ids := []int64{}
	for _, r := range u.PipelineRepos() {
		if repoID == 0 || r.ID == repoID {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		if repoID != 0 {
			return nil, ErrDenied
		}
		return nil, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT a.repo_id,a.workflow_id,a.github_run_id,a.attempt,a.action,
 coalesce(a.command->>'Expected',''),coalesce(a.command->>'Target',''),coalesce(a.command->>'Reason',''),
 a.state,a.detail,actor.login,a.created_at
 FROM action_requests a JOIN users actor ON actor.id=a.actor_id
 JOIN workflow_policies p ON p.id=a.policy_id AND p.repo_id=a.repo_id
 WHERE a.repo_id=ANY($1::bigint[]) AND a.action IN ('plan','apply','restore')
 AND ((p.kind='migration' AND a.action IN ('plan','apply'))
 OR (a.action='restore' AND p.kind='cloudflare' AND $2::text<>'' AND p.project->>'account'=$2))
 ORDER BY a.created_at DESC,a.id DESC LIMIT 100`, ids, u.CloudflareAccount)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Rollback])
}
