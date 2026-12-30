package monitor

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
)

// PollOAuth leases one connection at a time. Only a signed-in, bound user's
// token can refresh a repository. Never use another user's credential on error.
func (s Store) PollOAuth(ctx context.Context, key []byte, days int) {
	for ctx.Err() == nil {
		var id, repoID int64
		var encrypted string
		var full bool
		err := s.DB.QueryRow(ctx, `WITH due AS (
    SELECT t.id,u.oauth_token FROM tracked_repos t
    JOIN users u ON u.id=t.user_id JOIN role_bindings b ON b.github_user_id=u.id
    WHERE github_repo_id IS NOT NULL AND next_sync_at<=now()
    AND EXISTS (SELECT FROM sessions WHERE user_id=u.id AND expires_at>now())
    ORDER BY next_sync_at LIMIT 1 FOR UPDATE OF t SKIP LOCKED
  ) UPDATE tracked_repos t SET next_sync_at=now()+interval '6 minutes'
    FROM due WHERE t.id=due.id RETURNING t.id,t.github_repo_id,due.oauth_token,
    t.backfilled_at IS NULL OR t.backfilled_at<now()-interval '15 minutes'`).Scan(&id, &repoID, &encrypted, &full)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				slog.Warn("OAuth sync queue unavailable")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
				continue
			}
		}
		start := time.Now().UTC().Add(-time.Hour)
		if full {
			start = time.Now().UTC().AddDate(0, 0, -days)
		}
		pass, stop := context.WithTimeout(ctx, 5*time.Minute)
		token, err := auth.DecryptToken(encrypted, key)
		if err == nil {
			err = s.syncOAuth(pass, gh.NewClient(pass, token), repoID, start, full)
		}
		stop()
		delay := time.Minute
		var failure *string
		if err != nil {
			msg := "sync failed"
			delay = 5 * time.Minute
			if pause, limited := retryDelay(err); limited {
				msg = "rate limited"
				delay = max(pause, delay)
			}
			failure = &msg
		}
		_, err = s.DB.Exec(ctx, `UPDATE tracked_repos SET next_sync_at=now()+$2*interval '1 second',
    sync_failure=$3::text, synced_at=CASE WHEN $3 IS NULL THEN now() ELSE synced_at END,
    backfilled_at=CASE WHEN $3 IS NULL AND $4 THEN now() ELSE backfilled_at END
    WHERE id=$1`, id, delay.Seconds(), failure, full)
		if err != nil && ctx.Err() == nil {
			slog.Warn("OAuth sync status unavailable")
		}
	}
}

func (s Store) syncOAuth(ctx context.Context, c *github.Client, id int64, since time.Time, full bool) error {
	repo, _, err := c.Repositories.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if repo.GetID() != id || repo.GetOwner().GetLogin() == "" || repo.GetName() == "" || !repo.GetPermissions()["pull"] {
		return auth.ErrDenied
	}
	s.Org = repo.GetOwner().GetLogin()
	_, err = s.DB.Exec(ctx, `INSERT INTO repositories(id,organization_id,owner_login,name,default_branch,visibility,archived)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(id) DO UPDATE SET owner_login=excluded.owner_login,
 name=excluded.name,default_branch=excluded.default_branch,visibility=excluded.visibility,archived=excluded.archived,
 changed_at=CASE WHEN (repositories.owner_login,repositories.name) IS DISTINCT FROM (excluded.owner_login,excluded.name)
 THEN clock_timestamp() ELSE repositories.changed_at END`, id, s.OrgID, s.Org, repo.GetName(), repo.GetDefaultBranch(), repo.GetVisibility(), repo.GetArchived())
	if err != nil {
		return err
	}
	if full {
		if err = s.syncWorkflows(ctx, c, repo); err != nil {
			return err
		}
	}
	if err := s.syncRuns(ctx, c, repo, since, time.Now().UTC().Truncate(time.Second)); err != nil {
		return err
	}
	if !repo.GetArchived() {
		// An unavailable deployment feed must not invalidate a successful run sync.
		if err := s.syncEnvironment(ctx, c, id, repo.GetName()); err != nil && ctx.Err() == nil {
			slog.Warn("could not sync deployment snapshot", "repository_id", id)
		}
	}
	return nil
}
