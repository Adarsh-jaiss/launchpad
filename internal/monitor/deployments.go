package monitor

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
)

var deploymentSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Fetch only a bounded recent window. Do not store arbitrary payloads,
// descriptions, signed log links or target URLs supplied by a workflow.
func readDeployments(ctx context.Context, c *github.Client, owner, repo, env string) ([]Deployment, error) {
	list, _, err := c.Repositories.ListDeployments(ctx, owner, repo, &github.DeploymentsListOptions{
		Environment: env, ListOptions: github.ListOptions{PerPage: 5},
	})
	if err != nil {
		return nil, err
	}
	if len(list) > 5 {
		return nil, errors.New("unexpected deployment page")
	}
	out := make([]Deployment, 0, len(list))
	for _, item := range list {
		if item.GetID() < 1 || item.GetCreatedAt().IsZero() || !strings.EqualFold(item.GetEnvironment(), env) || !deploymentSHA.MatchString(item.GetSHA()) {
			return nil, errors.New("unexpected deployment identity")
		}
		d := Deployment{ID: item.GetID(), SHA: item.GetSHA(), Ref: item.GetRef(), Actor: item.GetCreator().GetLogin(), Created: item.GetCreatedAt().Time, State: "unknown"}
		statuses, _, err := c.Repositories.ListDeploymentStatuses(ctx, owner, repo, d.ID, &github.ListOptions{PerPage: 1})
		if err != nil {
			return nil, err
		}
		if len(statuses) > 0 {
			status := statuses[0]
			if status.GetID() < 1 || status.GetCreatedAt().IsZero() || status.GetEnvironment() != "" && !strings.EqualFold(status.GetEnvironment(), env) {
				return nil, errors.New("unexpected deployment status")
			}
			t := status.GetCreatedAt().Time
			d.StatusID, d.Reported = status.GetID(), &t
			switch state := status.GetState(); state {
			case "pending", "success", "failure", "error", "inactive", "in_progress", "queued":
				d.State = state
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// Claim one due environment across all users connected to this repo.
// A failed read leaves the last complete snapshot intact. No transaction
// spans a GitHub call. This feed never updates Cloudflare restore targets.
func (s Store) syncEnvironment(ctx context.Context, c *github.Client, repoID int64, repo string) {
	var envID int64
	var env string
	var lease time.Time
	err := s.DB.QueryRow(ctx, `WITH due AS (
        SELECT e.id FROM service_environments e JOIN services v ON v.id=e.service_id
        WHERE e.repo_id=$1 AND NOT v.archived AND e.next_sync_at<=now()
        ORDER BY e.next_sync_at,e.id LIMIT 1 FOR UPDATE OF e SKIP LOCKED)
        UPDATE service_environments e SET next_sync_at=now()+interval '2 minutes'
        FROM due WHERE e.id=due.id RETURNING e.id,e.name,e.next_sync_at`, repoID).Scan(&envID, &env, &lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		slog.Warn("deployment sync queue unavailable")
		return
	}
	pass, cancel := context.WithTimeout(ctx, 25*time.Second)
	reports, fetchErr := readDeployments(pass, c, s.Org, repo, env)
	cancel()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var failure *string
		delay := 5 * time.Minute
		if fetchErr != nil {
			message := "GitHub deployments unavailable"
			if wait, limited := retryDelay(fetchErr); limited {
				message = "GitHub rate limited"
				delay = max(wait, delay)
			}
			failure = &message
		}
		tag, err := tx.Exec(ctx, `UPDATE service_environments e SET next_sync_at=now()+$3*interval '1 second',
            sync_failure=$4::text,synced_at=CASE WHEN $4 IS NULL THEN now() ELSE synced_at END
            FROM services v WHERE v.id=e.service_id AND NOT v.archived AND e.id=$1 AND e.next_sync_at=$2`,
			envID, lease, delay.Seconds(), failure)
		if err != nil || tag.RowsAffected() == 0 || fetchErr != nil {
			return err
		}
		for _, d := range reports {
			_, err = tx.Exec(ctx, `INSERT INTO github_deployments(repo_id,environment_id,deployment_id,sha,git_ref,actor,created_at,status_id,state,reported_at)
              VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
              ON CONFLICT(repo_id,deployment_id) DO UPDATE SET status_id=excluded.status_id,state=excluded.state,reported_at=excluded.reported_at
              WHERE github_deployments.environment_id=excluded.environment_id AND github_deployments.sha=excluded.sha
              AND (coalesce(excluded.reported_at,'epoch'),excluded.status_id)>
                  (coalesce(github_deployments.reported_at,'epoch'),github_deployments.status_id)`,
				repoID, envID, d.ID, d.SHA, d.Ref, d.Actor, d.Created, d.StatusID, d.State, d.Reported)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		slog.Warn("could not save deployment snapshot")
	}
}
