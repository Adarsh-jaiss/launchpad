package monitor

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Run describes a single attempt, independent of deployment or runtime health.
type Run struct {
	ID              int64     `json:"run_id"`
	Attempt         int       `json:"attempt"`
	RepoID          int64     `json:"repository_id"`
	Owner           string    `json:"owner"`
	Repo            string    `json:"repository"`
	WorkflowID      int64     `json:"workflow_id"`
	Workflow        string    `json:"workflow"`
	Number          int       `json:"run_number"`
	Title           string    `json:"title"`
	Branch          string    `json:"branch"`
	SHA             string    `json:"sha"`
	Actor           string    `json:"actor"`
	TriggeringActor string    `json:"triggering_actor"`
	Event           string    `json:"event"`
	Status          string    `json:"status"`
	Conclusion      string    `json:"conclusion"`
	Created         time.Time `json:"created_at"`
	Updated         time.Time `json:"updated_at"`
}

// Filter contains validated query parameters. Repository scope comes from the session.
type Filter struct {
	RepoID, ServiceID                       int64
	Search, Status, Actor, Branch, Workflow string
	From, Until                             *time.Time
	before                                  *time.Time
	runID                                   int64
	attempt                                 int
}

// Statuses includes GitHub statuses and conclusions used as filters.
var Statuses = []string{"queued", "pending", "requested", "waiting", "in_progress", "completed", "success", "failure", "cancelled", "timed_out", "skipped", "neutral", "action_required", "stale", "startup_failure", "unknown"}

// ParseFilter rejects unsupported filters instead of displaying a broader set of results.
func ParseFilter(q url.Values) (Filter, error) {
	var f Filter
	invalid := errors.New("invalid pipeline filter")
	for name, values := range q {
		if len(values) != 1 || len(values[0]) > 256 || strings.ContainsRune(values[0], 0) {
			return f, invalid
		}
		value := strings.TrimSpace(values[0])
		switch name {
		case "q":
			f.Search = value
		case "branch":
			f.Branch = value
		case "actor":
			f.Actor = value
		case "workflow":
			f.Workflow = value
		case "status":
			if value != "" && !slices.Contains(Statuses, value) {
				return f, invalid
			}
			f.Status = value
		case "repository_id", "service_id":
			if value == "" {
				continue
			}
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id < 1 {
				return f, invalid
			}
			if name == "service_id" {
				f.ServiceID = id
			} else {
				f.RepoID = id
			}
		case "from", "to":
			if value == "" {
				continue
			}
			day, err := time.Parse(time.DateOnly, value)
			if err != nil {
				return f, invalid
			}
			if name == "from" {
				f.From = &day
			} else {
				day = day.AddDate(0, 0, 1)
				f.Until = &day
			}
		case "cursor":
			fields := strings.Split(value, ".")
			if len(fields) != 3 {
				return f, invalid
			}
			micros, e1 := strconv.ParseInt(fields[0], 10, 64)
			id, e2 := strconv.ParseInt(fields[1], 10, 64)
			attempt, e3 := strconv.ParseInt(fields[2], 10, 32)
			before := time.UnixMicro(micros)
			if e1 != nil || e2 != nil || e3 != nil || micros <= 0 || before.Year() > 9999 || id < 1 || attempt < 1 {
				return f, invalid
			}
			f.before = &before
			f.runID = id
			f.attempt = int(attempt)
		default:
			return f, invalid
		}
	}
	if f.From != nil && f.Until != nil && !f.From.Before(*f.Until) {
		return f, invalid
	}
	return f, nil
}

// Snapshot is shared by the HTML and JSON endpoints.
type Snapshot struct {
	Revision  time.Time       `json:"-"`
	Services  []ServiceRecord `json:"-"`
	Runs      []Run           `json:"runs"`
	Next      string          `json:"next_cursor,omitempty"`
	LastSync  *time.Time      `json:"last_sync_at"`
	Stale     bool            `json:"stale"`
	SyncError string          `json:"sync_error,omitempty"`
}

// Runs is also used outside the HTTP feed, without per-user sync metadata.
func (s Store) Runs(ctx context.Context, ids []int64, f Filter) (Snapshot, error) {
	return s.PipelinePage(ctx, ids, f, 0, false)
}

// PipelinePage sends the scoped feed and its metadata together. Read the
// revision before the runs so a change during rendering still invalidates it.
func (s Store) PipelinePage(ctx context.Context, ids []int64, f Filter, actor int64, fullPage bool) (Snapshot, error) {
	const limit = 30
	var page Snapshot
	if len(ids) == 0 && s.OAuth {
		return page, nil
	}
	var batch pgx.Batch
	if fullPage {
		batch.Queue(revisionSQL, s.OrgID, ids).QueryRow(func(row pgx.Row) error {
			return row.Scan(&page.Revision)
		})
	}
	if !s.OAuth {
		batch.Queue(`SELECT last_sync_at,coalesce(sync_error,'') FROM organizations WHERE id=$1`, s.OrgID).QueryRow(func(row pgx.Row) error {
			return row.Scan(&page.LastSync, &page.SyncError)
		})
	} else if actor > 0 {
		batch.Queue(`SELECT CASE WHEN count(*)=count(synced_at) THEN min(synced_at) END,
            coalesce(max(sync_failure),'') FROM tracked_repos WHERE user_id=$1 AND github_repo_id=ANY($2::bigint[])
            AND ($3::bigint=0 OR github_repo_id=$3)`, actor, ids, f.RepoID).QueryRow(func(row pgx.Row) error {
			return row.Scan(&page.LastSync, &page.SyncError)
		})
	}
	s.queueRuns(&batch, ids, f, limit+1, &page.Runs)
	if fullPage && s.OAuth {
		s.queueServices(&batch, ids, &page.Services)
	}
	if err := s.DB.SendBatch(ctx, &batch).Close(); err != nil {
		return Snapshot{}, err
	}
	if s.OAuth {
		page.Stale = actor > 0 && (page.LastSync == nil || page.SyncError != "" || time.Since(*page.LastSync) > 3*time.Minute)
	} else {
		page.Stale = page.LastSync == nil || page.SyncError != "" || time.Since(*page.LastSync) > 2*syncInterval
	}
	if len(page.Runs) > limit {
		page.Runs = page.Runs[:limit]
		last := page.Runs[limit-1]
		page.Next = fmt.Sprintf("%d.%d.%d", last.Created.UnixMicro(), last.ID, last.Attempt)
	}
	return page, nil
}

func (s Store) queueRuns(batch *pgx.Batch, ids []int64, f Filter, limit int, dst *[]Run) {
	batch.Queue(`
 SELECT w.github_run_id,w.attempt,r.id,coalesce(r.owner_login,$15),r.name,w.workflow_id,w.workflow_name,w.run_number,
 w.title,w.branch,w.sha,w.actor,w.triggering_actor,w.event,w.status,w.conclusion,w.created_at,w.updated_at
 FROM workflow_runs w JOIN repositories r ON r.id=w.repository_id
 WHERE r.organization_id=$1 AND r.installed AND r.id=ANY($2::bigint[])
 AND ($3::bigint=0 OR r.id=$3)
 AND ($16::bigint=0 OR EXISTS (SELECT 1 FROM services s WHERE s.id=$16 AND s.repo_id=w.repository_id AND s.workflow_id=w.workflow_id))
 AND ($4::text='' OR w.status=$4 OR w.conclusion=$4)
 AND ($5::text='' OR w.branch=$5)
 AND ($6::text='' OR lower(w.actor)=lower($6) OR lower(w.triggering_actor)=lower($6))
 AND ($7::text='' OR w.workflow_name=$7)
 AND ($8::text='' OR position(lower($8) in lower(concat_ws(' ',r.name,w.title,w.workflow_name,w.sha,w.github_run_id)))>0)
 AND ($9::timestamptz IS NULL OR w.created_at >= $9)
 AND ($10::timestamptz IS NULL OR w.created_at < $10)
 AND ($11::timestamptz IS NULL OR (w.created_at,w.github_run_id,w.attempt)<($11,$12::bigint,$13::int))
 ORDER BY w.created_at DESC,w.github_run_id DESC,w.attempt DESC LIMIT $14`,
		s.OrgID, ids, f.RepoID, f.Status, f.Branch, f.Actor, f.Workflow, f.Search, f.From, f.Until, f.before, f.runID, f.attempt, limit, s.Org, f.ServiceID).Query(func(rows pgx.Rows) error {
		runs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Run])
		*dst = runs
		return err
	})
}

const revisionSQL = `SELECT coalesce(max(changed_at),'epoch'::timestamptz) FROM repositories
 WHERE organization_id=$1 AND installed AND id=ANY($2::bigint[])`

// Revision is scoped to the user's repository IDs. Clients refresh on reconnect.
func (s Store) Revision(ctx context.Context, ids []int64) (time.Time, error) {
	var revision time.Time
	err := s.DB.QueryRow(ctx, revisionSQL, s.OrgID, ids).Scan(&revision)
	return revision, err
}
