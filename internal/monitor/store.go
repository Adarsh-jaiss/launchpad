// Package monitor projects GitHub activity into the dedicated PostgreSQL database.
package monitor

import (
	"context"
	"errors"
	"strings"

	"github.com/adarsh-jaiss/launchpad/internal/database"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
)

// Store is bound to one workspace for its lifetime.
type Store struct {
	OAuth bool
	DB    interface {
		database.Pool
		Begin(context.Context) (pgx.Tx, error)
		SendBatch(context.Context, *pgx.Batch) pgx.BatchResults
	}
	Org                   string
	OrgID, InstallationID int64
}

// Bind refuses to silently reuse another tenant's history or role bindings.
func (s Store) Bind(ctx context.Context) error {
	if s.OAuth {
		if s.OrgID >= 0 || s.InstallationID != 0 {
			return errors.New("invalid OAuth workspace")
		}
		// Bootstrap only on the first bind. Revoking the admin must survive restarts.
		var bound bool
		err := s.DB.QueryRow(ctx, `WITH new_workspace AS (
   INSERT INTO organizations(id,login,installation_id) VALUES ($1,$2,0)
   ON CONFLICT(singleton) DO NOTHING RETURNING id
  ), bootstrap AS (
   INSERT INTO role_bindings(github_user_id,role) SELECT -id,'admin' FROM new_workspace
   ON CONFLICT DO NOTHING
  ) SELECT EXISTS(SELECT FROM new_workspace) OR EXISTS(SELECT FROM organizations WHERE id=$1 AND installation_id=0)`, s.OrgID, s.Org).Scan(&bound)
		if err != nil {
			return err
		}
		if !bound {
			return errors.New("database bound to another GitHub workspace")
		}
		return nil
	}
	tag, err := s.DB.Exec(ctx, `
 INSERT INTO organizations(id,login,installation_id) VALUES ($1,$2,$3)
 ON CONFLICT(singleton) DO UPDATE SET login=excluded.login
 WHERE organizations.id=excluded.id AND organizations.installation_id=excluded.installation_id`, s.OrgID, s.Org, s.InstallationID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("database bound to another organization or installation")
	}
	return nil
}

func (s Store) belongs(repo *github.Repository) bool {
	return repo.GetID() > 0 && repo.GetName() != "" && repo.GetOwner().GetID() == s.OrgID &&
		strings.EqualFold(repo.GetOwner().GetLogin(), s.Org)
}

const insertRepo = `INSERT INTO repositories(id,organization_id,name,default_branch,visibility,archived)
 VALUES($1,$2,$3,$4,$5,$6) `

func saveRepo(ctx context.Context, db database.Pool, repo *github.Repository, authoritative bool) error {
	// An old signed delivery can introduce a repository, but must never undo removal or rename.
	query := insertRepo + "ON CONFLICT(id) DO NOTHING"
	if authoritative {
		query = insertRepo + `ON CONFLICT(id) DO UPDATE SET
 name=excluded.name, default_branch=excluded.default_branch, visibility=excluded.visibility,
 archived=excluded.archived, installed=true`
	}
	_, err := db.Exec(ctx, query, repo.GetID(), repo.GetOwner().GetID(), repo.GetName(), repo.GetDefaultBranch(), repo.GetVisibility(), repo.GetArchived())
	return err
}

func validRun(repoID int64, run *github.WorkflowRun) bool {
	return run.GetID() > 0 && run.GetRunAttempt() > 0 && run.GetWorkflowID() > 0 &&
		!run.GetCreatedAt().IsZero() && !run.GetUpdatedAt().IsZero() &&
		(run.GetRepository() == nil || run.GetRepository().GetID() == repoID)
}

func runStatus(status string) string {
	switch status {
	case "queued", "waiting", "in_progress", "completed", "pending", "requested":
		return status
	default:
		return "unknown"
	}
}

// The REST reconciler may correct terminal metadata. A webhook can never reopen a
// completed attempt. A rerun has a different primary key.
func saveRun(ctx context.Context, db database.Pool, repoID int64, run *github.WorkflowRun, authoritative bool) error {
	if !validRun(repoID, run) {
		return errors.New("invalid workflow run")
	}
	_, err := db.Exec(ctx, `
 INSERT INTO workflow_runs(repository_id,github_run_id,attempt,workflow_id,workflow_name,
 run_number,title,branch,sha,actor,triggering_actor,event,status,conclusion,created_at,updated_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
 ON CONFLICT(github_run_id,attempt) DO UPDATE SET
 status=excluded.status, conclusion=excluded.conclusion, updated_at=excluded.updated_at,
 title=excluded.title, workflow_name=excluded.workflow_name, triggering_actor=excluded.triggering_actor
 WHERE workflow_runs.repository_id=excluded.repository_id
 AND (workflow_runs.status,workflow_runs.conclusion,workflow_runs.updated_at,workflow_runs.title,workflow_runs.workflow_name,workflow_runs.triggering_actor)
 IS DISTINCT FROM (excluded.status,excluded.conclusion,excluded.updated_at,excluded.title,excluded.workflow_name,excluded.triggering_actor)
 AND excluded.updated_at>=workflow_runs.updated_at
 AND (workflow_runs.status!='completed' OR ($17 AND excluded.status='completed'))
 AND (excluded.updated_at>workflow_runs.updated_at OR $17 OR excluded.status='completed'
      OR (excluded.status='in_progress' AND workflow_runs.status IN ('requested','pending','queued','waiting')))`,
		repoID, run.GetID(), run.GetRunAttempt(), run.GetWorkflowID(), run.GetName(),
		run.GetRunNumber(), run.GetDisplayTitle(), run.GetHeadBranch(), run.GetHeadSHA(), run.GetActor().GetLogin(),
		run.GetTriggeringActor().GetLogin(), run.GetEvent(), runStatus(run.GetStatus()), run.GetConclusion(),
		run.GetCreatedAt().Time, run.GetUpdatedAt().Time, authoritative)
	return err
}
