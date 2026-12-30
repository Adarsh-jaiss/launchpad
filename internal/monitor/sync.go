package monitor

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
)

const syncInterval = 15 * time.Minute

// Reconcile runs serially so a slow or rate-limited sync cannot overlap the next pass.
func (s Store) Reconcile(ctx context.Context, app *gh.Installation, days int) {
	for ctx.Err() == nil {
		pass, cancel := context.WithTimeout(ctx, 10*time.Minute)
		client, err := app.Reader(pass)
		if err == nil {
			err = s.sync(pass, client, time.Now().UTC().AddDate(0, 0, -days))
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		delay := syncInterval
		var status *string
		if err != nil {
			app.Invalidate()
			reason := "sync failed"
			if pause, limited := retryDelay(err); limited {
				reason = "rate limited"
				delay = max(delay, pause)
			}
			status = &reason
			slog.Warn("installation sync incomplete", "reason", reason, "retry_in", delay)
		}
		record, stop := context.WithTimeout(ctx, 5*time.Second)
		_, err = s.DB.Exec(record, `UPDATE organizations SET sync_error=$1::text,
 last_sync_at=CASE WHEN $1 IS NULL THEN now() ELSE last_sync_at END WHERE id=$2`, status, s.OrgID)
		stop()
		if err != nil {
			slog.Warn("cannot persist integration status")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func retryDelay(err error) (time.Duration, bool) {
	var primary *github.RateLimitError
	var secondary *github.AbuseRateLimitError
	var other *github.ErrorResponse
	switch {
	case errors.As(err, &primary):
		return time.Until(primary.Rate.Reset.Time) + time.Second, true
	case errors.As(err, &secondary):
		if secondary.RetryAfter != nil {
			return *secondary.RetryAfter, true
		}
		return time.Minute, true
	case errors.As(err, &other) && other.Response != nil && other.Response.StatusCode == http.StatusTooManyRequests:
		seconds, _ := strconv.Atoi(other.Response.Header.Get("Retry-After"))
		return time.Duration(seconds) * time.Second, true
	}
	return 0, false
}

func pages(fetch func(github.ListOptions) (*github.Response, error)) error {
	for page := 1; ; {
		resp, err := fetch(github.ListOptions{Page: page, PerPage: 100})
		if err != nil {
			return err
		}
		if resp.NextPage == 0 {
			return nil
		}
		if resp.NextPage <= page {
			return errors.New("invalid pagination")
		}
		page = resp.NextPage
	}
}

func (s Store) sync(ctx context.Context, client *github.Client, since time.Time) error {
	var repos []*github.Repository
	err := pages(func(opts github.ListOptions) (*github.Response, error) {
		list, resp, err := client.Apps.ListRepos(ctx, &opts)
		if err != nil {
			return resp, err
		}
		for _, repo := range list.Repositories {
			if !s.belongs(repo) {
				return nil, errors.New("unexpected repository owner")
			}
			repos = append(repos, repo)
		}
		return resp, nil
	})
	if err != nil {
		return err
	}
	// Apply removals only after every page succeeded. Keep historical identities.
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		ids := make([]int64, 0, len(repos))
		for _, repo := range repos {
			if err := saveRepo(ctx, tx, repo, true); err != nil {
				return err
			}
			ids = append(ids, repo.GetID())
		}
		_, err := tx.Exec(ctx, "UPDATE repositories SET installed=false WHERE organization_id=$1 AND NOT(id=ANY($2::bigint[]))", s.OrgID, ids)
		return err
	})
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if err := s.syncWorkflows(ctx, client, repo); err != nil {
			return err
		}
		if err := s.syncRuns(ctx, client, repo, since, time.Now().UTC().Truncate(time.Second)); err != nil {
			return err
		}
	}
	return nil
}

func (s Store) syncWorkflows(ctx context.Context, client *github.Client, repo *github.Repository) error {
	var workflows []*github.Workflow
	err := pages(func(opts github.ListOptions) (*github.Response, error) {
		list, resp, err := client.Actions.ListWorkflows(ctx, s.Org, repo.GetName(), &opts)
		if err != nil {
			return resp, err
		}
		workflows = append(workflows, list.Workflows...)
		return resp, nil
	})
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE workflows SET state='removed' WHERE repository_id=$1", repo.GetID())
		if err != nil {
			return err
		}
		for _, wf := range workflows {
			_, err = tx.Exec(ctx, `INSERT INTO workflows(repository_id,github_workflow_id,name,path,state)
 VALUES ($1,$2,$3,$4,$5) ON CONFLICT(repository_id,github_workflow_id)
 DO UPDATE SET name=excluded.name,path=excluded.path,state=excluded.state`,
				repo.GetID(), wf.GetID(), wf.GetName(), wf.GetPath(), wf.GetState())
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s Store) syncRuns(ctx context.Context, client *github.Client, repo *github.Repository, from, to time.Time) error {
	from = from.Truncate(time.Second)
	return pages(func(opts github.ListOptions) (*github.Response, error) {
		runs, resp, err := client.Actions.ListRepositoryWorkflowRuns(ctx, s.Org, repo.GetName(), &github.ListWorkflowRunsOptions{
			Created: from.Format(time.RFC3339) + ".." + to.Format(time.RFC3339), ListOptions: opts,
		})
		if err != nil {
			return resp, err
		}
		// Split dense windows to avoid silently truncating filtered results.
		if opts.Page == 1 && runs.GetTotalCount() > 1000 {
			if !from.Before(to) {
				return nil, errors.New("workflow window too dense")
			}
			mid := from.Add(to.Sub(from) / 2).Truncate(time.Second)
			if err := s.syncRuns(ctx, client, repo, mid.Add(time.Second), to); err != nil {
				return nil, err
			}
			return &github.Response{}, s.syncRuns(ctx, client, repo, from, mid)
		}
		err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			for _, run := range runs.WorkflowRuns {
				if err := saveRun(ctx, tx, repo.GetID(), run, true); err != nil {
					return err
				}
			}
			return nil
		})
		return resp, err
	})
}
