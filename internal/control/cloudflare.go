package control

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/nacl/box"
)

var (
	ErrProject = errors.New("check the project name, account ID, Docker directories, ports and unique routes")
	ErrKit     = errors.New("commit the current workflow kit, protect the default branch and set the launchpad-cloudflare environment to protected branches only")
	ErrAccount = errors.New("check the Cloudflare account ID, API token and workers.dev subdomain")
	ErrSecret  = errors.New("GitHub could not save the scoped environment secret. Check repository admin permissions")
)

// Verify the deployment programs at the reviewed commit, including all runtime modules.
func checkKit(ctx context.Context, c *github.Client, r gh.Repo, d Definition) error {
	if !d.Cloudflare {
		return ErrKit
	}
	env, _, err := c.Repositories.GetEnvironment(ctx, r.Owner, r.Name, cf.Environment)
	if err != nil || !env.GetDeploymentBranchPolicy().GetProtectedBranches() {
		return ErrKit
	}
	for path, source := range cf.Scripts() {
		file, _, _, err := c.Repositories.GetContents(ctx, r.Owner, r.Name, path, &github.RepositoryContentGetOptions{Ref: d.Head})
		if err != nil || file.GetType() != "file" || file.GetPath() != path || file.GetSHA() == "" {
			return ErrKit
		}
		text, err := file.GetContent()
		if err != nil || text != source {
			return ErrKit
		}
	}
	return nil
}

func saveSecret(ctx context.Context, c *github.Client, repoID int64, token string) error {
	key, _, err := c.Actions.GetEnvPublicKey(ctx, int(repoID), cf.Environment)
	if err != nil || key.GetKeyID() == "" {
		return ErrSecret
	}
	bytes, err := base64.StdEncoding.DecodeString(key.GetKey())
	if err != nil || len(bytes) != 32 {
		return ErrSecret
	}
	encrypted, err := box.SealAnonymous(nil, []byte(token), (*[32]byte)(bytes), rand.Reader)
	if err != nil {
		return ErrSecret
	}
	_, err = c.Actions.CreateOrUpdateEnvSecret(ctx, int(repoID), cf.Environment, &github.EncryptedSecret{
		Name: "LAUNCHPAD_CF_TOKEN", KeyID: key.GetKeyID(), EncryptedValue: base64.StdEncoding.EncodeToString(encrypted)})
	if err != nil {
		return ErrSecret
	}
	return nil
}

// SetCloudflare verifies a user's account without storing the verification token.
// A stale page cannot silently replace a more recent connection.
func (s Service) SetCloudflare(ctx context.Context, u *auth.ContextUser, account, token string) error {
	if !u.OAuthMode() || u.Preview {
		return ErrDenied
	}
	if account == "" {
		if !u.CloudflareEnabled() || token != "" {
			return ErrInvalid
		}
	} else {
		if u.CloudflareEnabled() {
			return ErrConflict
		}
		if !validCloudToken(token) {
			return ErrAccount
		}
		if _, err := s.Edge.Subdomain(ctx, account, token); err != nil {
			return ErrAccount
		}
	}
	tag, err := s.DB.Exec(ctx, `WITH changed AS (
 UPDATE users SET cloudflare_account=nullif($2::text,'') WHERE id=$1 AND coalesce(cloudflare_account,'')=$3
 RETURNING id
) INSERT INTO audit_logs(actor_id,action,target,outcome)
 SELECT id, CASE WHEN $2='' THEN 'integration.disconnect' ELSE 'integration.connect' END,
 'cloudflare','succeeded' FROM changed`, u.ID, account, u.CloudflareAccount)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrStale
	}
	return nil
}

func validCloudToken(token string) bool {
	return len(token) >= 20 && len(token) <= 512 && !strings.ContainsAny(token, " \r\n\t")
}

// Connect verifies the account and installs an encrypted environment secret.
// No Cloudflare token is retained in the Launchpad database.
func (s Service) Connect(ctx context.Context, u *auth.ContextUser, r gh.Repo, p cf.Project, token string) error {
	if !u.CloudflareEnabled() || u.CloudflareAccount != p.Account || u.Role != "admin" || !r.Admin || !u.Connected[r.ID] || r.Archived {
		return ErrDenied
	}
	if !validCloudToken(token) {
		return ErrAccount
	}
	if _, _, existing, err := s.Project(ctx, r.ID); err != nil {
		return err
	} else if existing.Name != "" {
		return ErrConflict
	}
	c := s.Client(ctx, u.OAuthToken)
	wf, _, err := c.Actions.GetWorkflowByFileName(ctx, r.Owner, r.Name, "launchpad-cloudflare.yml")
	if err != nil {
		return ErrKit
	}
	d, err := Inspect(ctx, c, r, wf.GetID())
	if err != nil || checkKit(ctx, c, r, d) != nil {
		return ErrKit
	}
	p.Subdomain, err = s.Edge.Subdomain(ctx, p.Account, token)
	if err != nil {
		return ErrAccount
	}
	// Reserve the repository before replacing a GitHub secret. A pending policy
	// cannot dispatch until the upload succeeds.
	var id string
	err = s.DB.QueryRow(ctx, `INSERT INTO workflow_policies(repo_id,workflow_id,full_name,branch,path,blob,kind,approved_by,project)
 VALUES($1,$2,$3,$4,$5,$6,'cloudflare',$7,$8) RETURNING id::text`, r.ID, d.ID, d.FullName, d.Branch, d.Path, d.Blob, u.ID, p).Scan(&id)
	if err != nil {
		return conflict(err)
	}
	if err = saveSecret(ctx, c, r.ID, token); err != nil {
		_, _ = s.DB.Exec(ctx, `UPDATE workflow_policies SET revoked_by=$2,revoked_at=now() WHERE id=$1`, id, u.ID)
		return err
	}
	_, err = s.DB.Exec(ctx, `UPDATE workflow_policies SET cloud_ready=true WHERE id=$1 AND revoked_at IS NULL`, id)
	return err
}

// Project returns one workspace-wide connection for an immutable repository.
func (s Service) Project(ctx context.Context, repo int64) (int64, Policy, cf.Project, error) {
	var wf int64
	var p Policy
	var project cf.Project
	err := s.DB.QueryRow(ctx, `SELECT workflow_id,id::text,kind,full_name,branch,path,blob,project,cloud_ready
 FROM workflow_policies WHERE repo_id=$1 AND kind='cloudflare' AND revoked_at IS NULL`, repo).Scan(&wf, &p.ID, &p.Kind, &p.FullName, &p.Branch, &p.Path, &p.Blob, &project, &p.Ready)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, p, project, nil
	}
	return wf, p, project, err
}

// CloudRelease is the last successful observation. Its SHA is the original
// deployment's source, which can differ from the restoring workflow's SHA.
type CloudRelease struct {
	ID, Version, SHA string
	Observed         time.Time
}

type CloudRequest struct {
	Request
	Login   string
	Release CloudRelease
}

func (s Service) LatestRelease(ctx context.Context, policy string) (CloudRelease, error) {
	var v CloudRelease
	err := s.DB.QueryRow(ctx, `SELECT cr.release_id::text,cr.worker_version::text,original.head_sha,cr.observed_at
      FROM cloudflare_releases cr JOIN action_requests a ON a.id=cr.request_id
      JOIN action_requests original ON original.id=cr.release_id AND original.policy_id=cr.policy_id
      WHERE cr.policy_id=$1 AND a.policy_id=cr.policy_id AND a.state='succeeded'
      AND original.action='deploy' AND original.state='succeeded'
      ORDER BY cr.observed_at DESC LIMIT 1`, policy).Scan(&v.ID, &v.Version, &v.SHA, &v.Observed)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	return v, err
}

func (s Service) CloudHistory(ctx context.Context, repo int64, policy string) ([]CloudRequest, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+fields+`,u.login,coalesce(cr.release_id::text,''),coalesce(cr.worker_version::text,''),
        coalesce(original.head_sha,''),coalesce(cr.observed_at,'epoch')
      FROM action_requests a JOIN users u ON u.id=a.actor_id
      LEFT JOIN cloudflare_releases cr ON cr.request_id=a.id AND cr.policy_id=a.policy_id AND a.state='succeeded'
      LEFT JOIN action_requests original ON original.id=cr.release_id AND original.policy_id=a.policy_id
      WHERE a.repo_id=$1 AND a.policy_id=$2 AND a.action IN ('deploy','restore')
      ORDER BY a.created_at DESC LIMIT 30`, repo, policy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []CloudRequest
	for rows.Next() {
		var v CloudRequest
		if err = rows.Scan(&v.ID, &v.Actor, &v.RepoID, &v.WorkflowID, &v.Connection, &v.Command, &v.State, &v.Detail, &v.RunID, &v.Attempt, &v.Created,
			&v.Login, &v.Release.ID, &v.Release.Version, &v.Release.SHA, &v.Release.Observed); err != nil {
			return nil, err
		}
		history = append(history, v)
	}
	return history, rows.Err()
}

// CheckRelease never promotes a probe into a new restore candidate.
func (s Service) CheckRelease(ctx context.Context, project cf.Project, want CloudRelease) error {
	if !uuid.MatchString(want.ID) || !uuid.MatchString(want.Version) {
		return ErrStale
	}
	observation, err := s.Edge.Observe(ctx, project, want.ID)
	if err != nil || observation.Version != want.Version {
		return ErrStale
	}
	return nil
}

func (s Service) prepareCloud(ctx context.Context, c *github.Client, r gh.Repo, d *Definition, q Request, account string) error {
	cmd := q.Command
	wf, p, project, err := s.Project(ctx, r.ID)
	if err != nil {
		return err
	}
	if account == "" || project.Account != account {
		return ErrDenied
	}
	if wf != q.WorkflowID || !p.Ready || p.ID != cmd.PolicyID || !p.Matches(*d) {
		return ErrStale
	}
	if err = checkKit(ctx, c, r, *d); err != nil {
		return err
	}
	if cmd.Action == "restore" {
		if cmd.Confirm != "RESTORE "+project.Name {
			return ErrInvalid
		}
		active, err := s.LatestRelease(ctx, p.ID)
		if err != nil || active.ID != cmd.Expected {
			return ErrStale
		}
		var version string
		err = s.DB.QueryRow(ctx, `SELECT cr.worker_version::text FROM cloudflare_releases cr JOIN action_requests a ON cr.request_id=a.id
  WHERE cr.request_id=$1 AND cr.policy_id=$2 AND a.action='deploy' AND a.state='succeeded'`, cmd.Target, p.ID).Scan(&version)
		if err != nil || !uuid.MatchString(version) {
			return ErrStale
		}
		if err = s.CheckRelease(ctx, project, active); err != nil {
			return ErrStale
		}
		d.Restore = &cf.Restore{Expected: active.ID, ExpectedVersion: active.Version, Target: cmd.Target, Version: version}
	}
	d.Project = project
	return nil
}

func cloudInputs(q Request, d Definition) map[string]string {
	project, _ := json.Marshal(d.Project)
	restore, _ := json.Marshal(d.Restore)
	return map[string]string{"request_id": q.ID, "project": string(project), "expected_sha": q.Command.Head, "restore": string(restore)}
}

// confirmCloud records evidence separately from a successful Actions conclusion.
func (s Service) confirmCloud(ctx context.Context, q Request) (string, string) {
	var project cf.Project
	err := s.DB.QueryRow(ctx, `SELECT project FROM workflow_policies WHERE id=$1 AND repo_id=$2`, q.Command.PolicyID, q.RepoID).Scan(&project)
	if err != nil {
		return "unknown", "Project unavailable for verification."
	}
	release := q.ID
	if q.Command.Action == "restore" {
		release = q.Command.Target
	}
	observed, err := s.Edge.Observe(ctx, project, release)
	if err != nil || !uuid.MatchString(observed.Version) {
		return "unknown", "GitHub finished but staging health or version could not be verified."
	}
	if q.Command.Action == "restore" {
		var expected string
		if s.DB.QueryRow(ctx, `SELECT worker_version::text FROM cloudflare_releases WHERE request_id=$1 AND policy_id=$2`, release, q.Command.PolicyID).Scan(&expected) != nil || expected != observed.Version {
			return "unknown", "Worker version mismatch."
		}
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO cloudflare_releases(request_id,policy_id,release_id,worker_version)
 VALUES($1,$2,$3,$4) ON CONFLICT(request_id) DO NOTHING`, q.ID, q.Command.PolicyID, release, observed.Version)
	if err != nil {
		return "unknown", "Could not record the observed version."
	}
	return "succeeded", "All staging health checks passed. Worker " + observed.Version
}
