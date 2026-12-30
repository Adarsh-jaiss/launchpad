package monitor

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type ServiceSpec struct {
	Slug, Name, Team, Description, Directory, DashboardURL string
	WorkflowID                                             int64
}
type ServiceRecord struct {
	ServiceSpec
	ID, RepoID, Revision               int64
	Archived                           bool
	Workflow, WorkflowState, LatestRun string
	Environments                       []Environment
}
type Environment struct {
	ID      int64
	Name    string
	Synced  *time.Time
	Failure string
	History []Deployment
}

func (e Environment) Stale() bool {
	return e.Synced == nil || e.Failure != "" || time.Since(*e.Synced) > 15*time.Minute
}

type Deployment struct {
	ID                     int64
	SHA, Ref, Actor, State string
	Created                time.Time
	StatusID               int64
	Reported               *time.Time
}
type WorkflowChoice struct {
	ID         int64
	Name, Path string
}

var (
	serviceSlug            = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	serviceDir             = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*(/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*)*$`)
	environmentName        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._/-]{0,99}$`)
	ErrServiceInvalid      = errors.New("check the service fields, directory and environment names")
	ErrServiceConflict     = errors.New("service revision, slug or GitHub environment conflict")
	ErrWorkflowUnavailable = errors.New("select an active workflow from this repository")
)

func plain(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0 && strings.TrimSpace(s) == s
}
func (spec ServiceSpec) Validate(environments []string) error {
	if !serviceSlug.MatchString(spec.Slug) || strings.HasSuffix(spec.Slug, "-") ||
		spec.Name == "" || !plain(spec.Name, 80) || spec.Team == "" || !plain(spec.Team, 80) ||
		!plain(spec.Description, 300) || spec.WorkflowID < 0 || len(spec.Directory) > 180 ||
		spec.Directory != "." && !serviceDir.MatchString(spec.Directory) || len(environments) > 10 {
		return ErrServiceInvalid
	}
	if spec.DashboardURL != "" {
		u, err := url.Parse(spec.DashboardURL)
		if err != nil || !plain(spec.DashboardURL, 500) || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(spec.DashboardURL, " \\") {
			return ErrServiceInvalid
		}
	}
	seen := map[string]bool{}
	for _, name := range environments {
		if !environmentName.MatchString(name) || !plain(name, 100) || seen[strings.ToLower(name)] {
			return ErrServiceInvalid
		}
		seen[strings.ToLower(name)] = true
	}
	return nil
}

// CanManageService requires both the local role and current GitHub admin access.
func CanManageService(u *auth.ContextUser, repo gh.Repo) bool {
	return u != nil && u.Role == "admin" && u.Connected[repo.ID] && repo.Admin && !repo.Archived
}

// SaveService reserves environment names permanently so history cannot silently
// move between services. An edit can append environment bindings.
func (s Store) SaveService(ctx context.Context, u *auth.ContextUser, repo gh.Repo, op string, id, revision int64, spec ServiceSpec, add []string) (int64, error) {
	if !s.OAuth || !CanManageService(u, repo) {
		return 0, auth.ErrDenied
	}
	switch op {
	case "register", "update":
		if err := spec.Validate(add); err != nil {
			return 0, err
		}
	case "archive", "reactivate":
		if len(add) > 0 {
			return 0, ErrServiceInvalid
		}
	default:
		return 0, ErrServiceInvalid
	}
	if op == "register" && (id != 0 || revision != 0) || op != "register" && (id < 1 || revision < 1) {
		return 0, ErrServiceInvalid
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var ok bool
		// Recheck the local connection and role inside the write transaction.
		err := tx.QueryRow(ctx, `SELECT true FROM tracked_repos t JOIN repositories r ON r.id=t.github_repo_id
          JOIN role_bindings b ON b.github_user_id=t.user_id
          WHERE t.user_id=$1 AND r.id=$2 AND r.organization_id=$3 AND b.role='admin'
          AND r.installed AND NOT r.archived FOR SHARE OF t,r,b`, u.ID, repo.ID, s.OrgID).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.ErrDenied
		}
		if err != nil {
			return err
		}
		if spec.WorkflowID != 0 {
			err = tx.QueryRow(ctx, `SELECT true FROM workflows WHERE repository_id=$1 AND github_workflow_id=$2 AND state='active' FOR SHARE`, repo.ID, spec.WorkflowID).Scan(&ok)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrWorkflowUnavailable
			}
			if err != nil {
				return err
			}
		}
		switch op {
		case "register":
			err = tx.QueryRow(ctx, `INSERT INTO services(repo_id,slug,name,team,description,directory,dashboard_url,workflow_id,changed_by)
                VALUES($1,$2,$3,$4,$5,$6,$7,nullif($8::bigint,0),$9) RETURNING id`, repo.ID, spec.Slug, spec.Name, spec.Team, spec.Description, spec.Directory, spec.DashboardURL, spec.WorkflowID, u.ID).Scan(&id)
		case "update":
			err = tx.QueryRow(ctx, `UPDATE services SET name=$1,team=$2,description=$3,directory=$4,dashboard_url=$5,workflow_id=nullif($6::bigint,0),
                changed_by=$7,revision=revision+1,changed_at=now()
                WHERE repo_id=$8 AND id=$9 AND revision=$10 AND slug=$11 AND NOT archived RETURNING id`,
				spec.Name, spec.Team, spec.Description, spec.Directory, spec.DashboardURL, spec.WorkflowID, u.ID, repo.ID, id, revision, spec.Slug).Scan(&id)
		default:
			err = tx.QueryRow(ctx, `UPDATE services SET archived=$1,changed_by=$2,changed_at=now(),revision=revision+1
                WHERE repo_id=$3 AND id=$4 AND revision=$5 AND archived<>$1 RETURNING id`, op == "archive", u.ID, repo.ID, id, revision).Scan(&id)
		}
		if err != nil {
			return err
		}
		if len(add) > 0 {
			var count int
			if err = tx.QueryRow(ctx, `SELECT count(*) FROM service_environments WHERE service_id=$1`, id).Scan(&count); err != nil {
				return err
			}
			if count+len(add) > 10 {
				return ErrServiceInvalid
			}
			_, err = tx.Exec(ctx, `INSERT INTO service_environments(repo_id,service_id,name) SELECT $1,$2,unnest($3::text[])`, repo.ID, id, add)
		}
		return err
	})
	var pe *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || errors.As(err, &pe) && pe.Code == "23505" {
		return 0, ErrServiceConflict
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (s Store) WorkflowOptions(ctx context.Context, repo int64) ([]WorkflowChoice, error) {
	rows, err := s.DB.Query(ctx, `SELECT github_workflow_id,w.name,path FROM workflows w JOIN repositories r ON r.id=w.repository_id
        WHERE r.organization_id=$1 AND r.installed AND r.id=$2 AND w.state='active' ORDER BY lower(w.name),path`, s.OrgID, repo)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[WorkflowChoice])
}

const serviceQuery = `SELECT s.id,s.repo_id,s.revision,s.archived,s.slug,s.name,s.team,s.description,s.directory,s.dashboard_url,
      coalesce(s.workflow_id,0),coalesce(w.name,''),coalesce(w.state,''),coalesce(run.state,''),
      coalesce(e.id,0),coalesce(e.name,''),e.synced_at,coalesce(e.sync_failure,''),
      coalesce(d.deployment_id,0),coalesce(d.sha,''),coalesce(d.git_ref,''),coalesce(d.actor,''),coalesce(d.state,''),coalesce(d.created_at,'epoch'),d.reported_at
    FROM services s JOIN repositories r ON r.id=s.repo_id
    LEFT JOIN workflows w ON w.repository_id=s.repo_id AND w.github_workflow_id=s.workflow_id
    LEFT JOIN LATERAL (SELECT coalesce(nullif(conclusion,''),status) AS state FROM workflow_runs
        WHERE repository_id=s.repo_id AND workflow_id=s.workflow_id ORDER BY created_at DESC,github_run_id DESC,attempt DESC LIMIT 1) run ON true
    LEFT JOIN service_environments e ON e.service_id=s.id
    LEFT JOIN LATERAL (SELECT * FROM github_deployments WHERE environment_id=e.id
        ORDER BY created_at DESC,deployment_id DESC LIMIT $4) d ON true
    WHERE r.organization_id=$1 AND r.installed AND s.repo_id=ANY($2::bigint[]) AND ($3::bigint=0 OR s.id=$3)
    ORDER BY lower(s.name),s.id,lower(e.name),d.created_at DESC,d.deployment_id DESC`

// Services returns the latest deployment per environment, or the last 30 per
// environment for a single service. Repository permissions always constrain it.
func (s Store) Services(ctx context.Context, ids []int64, id int64) ([]ServiceRecord, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	limit := 1
	if id > 0 {
		limit = 30
	}
	rows, err := s.DB.Query(ctx, serviceQuery, s.OrgID, ids, id, limit)
	if err != nil {
		return nil, err
	}
	return collectServices(rows)
}

func (s Store) queueServices(b *pgx.Batch, ids []int64, dst *[]ServiceRecord) {
	b.Queue(serviceQuery, s.OrgID, ids, int64(0), 1).Query(func(rows pgx.Rows) error {
		records, err := collectServices(rows)
		*dst = records
		return err
	})
}

func collectServices(rows pgx.Rows) ([]ServiceRecord, error) {
	defer rows.Close()
	var out []ServiceRecord
	for rows.Next() {
		var v ServiceRecord
		var e Environment
		var d Deployment
		if err := rows.Scan(&v.ID, &v.RepoID, &v.Revision, &v.Archived, &v.Slug, &v.Name, &v.Team, &v.Description, &v.Directory, &v.DashboardURL, &v.WorkflowID, &v.Workflow, &v.WorkflowState, &v.LatestRun,
			&e.ID, &e.Name, &e.Synced, &e.Failure, &d.ID, &d.SHA, &d.Ref, &d.Actor, &d.State, &d.Created, &d.Reported); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != v.ID {
			out = append(out, v)
		}
		service := &out[len(out)-1]
		if e.ID == 0 {
			continue
		}
		if len(service.Environments) == 0 || service.Environments[len(service.Environments)-1].ID != e.ID {
			service.Environments = append(service.Environments, e)
		}
		env := &service.Environments[len(service.Environments)-1]
		if d.ID != 0 {
			env.History = append(env.History, d)
		}
	}
	return out, rows.Err()
}

// ServiceRepository resolves a filter within the same authorization scope as Runs.
func (s Store) ServiceRepository(ctx context.Context, ids []int64, id int64) (int64, error) {
	var repo int64
	err := s.DB.QueryRow(ctx, `SELECT s.repo_id FROM services s JOIN repositories r ON r.id=s.repo_id
        WHERE r.organization_id=$1 AND r.installed AND s.repo_id=ANY($2::bigint[]) AND s.id=$3`, s.OrgID, ids, id).Scan(&repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return repo, err
}
