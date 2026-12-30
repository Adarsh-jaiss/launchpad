package control

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path"
	"sort"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
)

var (
	ErrBranch       = errors.New("protect the default branch and allow your GitHub user to commit the reviewed workflow. Launchpad cannot bypass branch rules")
	ErrFileConflict = errors.New("a kit path already contains different content. Review the downloaded kit and merge the changes in GitHub before retrying")
	ErrDockerfile   = errors.New("check each service directory for a committed Dockerfile on the default branch")
	ErrPublish      = errors.New("GitHub did not confirm the workflow commit. Check workflow permission, branch rules and the default branch before retrying")
	ErrEnvironment  = errors.New("could not verify the launchpad-cloudflare environment. Use Protected branches only and keep required reviewers")
	ErrIndexing     = errors.New("GitHub has not confirmed the workflow is active yet. Refresh and retry setup after GitHub indexes the commit")
	ErrQueue        = errors.New("the project is connected but the deployment request is unconfirmed. Check release history before deploying again")
)

// ReviewedBranch returns the exact default branch tip shown on the setup screen.
func ReviewedBranch(ctx context.Context, c *github.Client, r gh.Repo) (*github.Branch, error) {
	b, _, err := c.Repositories.GetBranch(ctx, r.Owner, r.Name, r.DefaultBranch, 0)
	if err != nil || b.GetName() != r.DefaultBranch || !b.GetProtected() || !sha.MatchString(b.GetCommit().GetSHA()) {
		return nil, ErrBranch
	}
	return b, nil
}

// publishKit makes one compare-and-swap commit. Neither file paths nor file
// bodies in the mutation come from form data. Existing user files are preserved.
func publishKit(ctx context.Context, c *github.Client, r gh.Repo, p cf.Project, expected string) (string, error) {
	live, _, err := c.Repositories.GetByID(ctx, r.ID)
	if err != nil || live.GetID() != r.ID || live.GetFullName() != r.FullName || live.GetDefaultBranch() != r.DefaultBranch || !live.GetPermissions()["admin"] || !live.GetPermissions()["push"] || live.GetArchived() {
		return "", ErrDenied
	}
	b, err := ReviewedBranch(ctx, c, r)
	if err != nil {
		return "", err
	}
	if b.GetCommit().GetSHA() != expected {
		return "", ErrStale
	}
	root := b.GetCommit().GetCommit().GetTree().GetSHA()
	if !sha.MatchString(root) {
		return "", ErrStale
	}
	tree, _, err := c.Git.GetTree(ctx, r.Owner, r.Name, root, true)
	if err != nil || tree.GetTruncated() || tree.GetSHA() != root {
		return "", ErrPublish
	}
	entries := map[string]*github.TreeEntry{}
	for _, entry := range tree.Entries {
		entries[entry.GetPath()] = entry
	}
	for _, service := range p.Services {
		entry := entries[path.Join(service.Directory, "Dockerfile")]
		if entry.GetType() != "blob" || entry.GetMode() == "120000" {
			return "", ErrDockerfile
		}
	}
	files := cf.Scripts()
	files[cf.Workflow] = cf.WorkflowSource()
	paths := make([]string, 0, len(files))
	for name := range files {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	var additions []map[string]string
	for _, name := range paths {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if entry := entries[parent]; entry != nil && entry.GetType() != "tree" {
				return "", ErrFileConflict
			}
		}
		if entry := entries[name]; entry != nil {
			if entry.GetType() != "blob" || entry.GetMode() == "120000" {
				return "", ErrFileConflict
			}
			file, _, _, err := c.Repositories.GetContents(ctx, r.Owner, r.Name, name, &github.RepositoryContentGetOptions{Ref: expected})
			if err != nil || file == nil || file.GetPath() != name || file.GetType() != "file" {
				return "", ErrFileConflict
			}
			body, err := file.GetContent()
			if err != nil || body != files[name] {
				return "", ErrFileConflict
			}
			continue
		}
		additions = append(additions, map[string]string{"path": name, "contents": base64.StdEncoding.EncodeToString([]byte(files[name]))})
	}
	if len(additions) == 0 {
		return expected, nil
	}
	input := map[string]any{
		"branch":          map[string]string{"repositoryNameWithOwner": r.FullName, "branchName": r.DefaultBranch},
		"expectedHeadOid": expected,
		"fileChanges":     map[string]any{"additions": additions},
		"message":         map[string]string{"headline": "Add Launchpad Cloudflare staging workflow"},
	}
	req, err := c.NewRequest(http.MethodPost, "graphql", map[string]any{
		"query":     `mutation Publish($input:CreateCommitOnBranchInput!){createCommitOnBranch(input:$input){commit{oid}}}`,
		"variables": map[string]any{"input": input},
	})
	if err != nil {
		return "", ErrPublish
	}
	var result struct {
		Data struct {
			CreateCommitOnBranch struct{ Commit struct{ OID string } }
		}
		Errors []struct{ Message string }
	}
	_, err = c.Do(ctx, req, &result)
	head := result.Data.CreateCommitOnBranch.Commit.OID
	if err != nil || len(result.Errors) != 0 || !sha.MatchString(head) {
		return "", ErrPublish
	}
	return head, nil
}

// Never reconfigure an existing environment or remove its deployment reviews.
func ensureEnvironment(ctx context.Context, c *github.Client, r gh.Repo) error {
	env, res, err := c.Repositories.GetEnvironment(ctx, r.Owner, r.Name, cf.Environment)
	if err != nil && res != nil && res.StatusCode == 404 {
		req, e := c.NewRequest("PUT", "repos/"+r.FullName+"/environments/"+cf.Environment, map[string]any{
			"deployment_branch_policy": map[string]bool{"protected_branches": true, "custom_branch_policies": false},
		})
		if e != nil {
			return ErrEnvironment
		}
		env = new(github.Environment)
		_, err = c.Do(ctx, req, env)
	}
	if err != nil || env.GetName() != cf.Environment || !env.GetDeploymentBranchPolicy().GetProtectedBranches() || env.GetDeploymentBranchPolicy().GetCustomBranchPolicies() {
		return ErrEnvironment
	}
	return nil
}

func installedWorkflow(ctx context.Context, c *github.Client, r gh.Repo, head string) (Definition, error) {
	for attempt := 0; attempt < 5; attempt++ {
		wf, res, err := c.Actions.GetWorkflowByFileName(ctx, r.Owner, r.Name, path.Base(cf.Workflow))
		if err == nil {
			d, err := Inspect(ctx, c, r, wf.GetID())
			if err != nil || !d.Cloudflare || d.Head != head {
				return Definition{}, ErrStale
			}
			if err := checkKit(ctx, c, r, d); err != nil {
				return Definition{}, err
			}
			return d, nil
		}
		if res == nil || res.StatusCode != 404 || attempt == 4 {
			break
		}
		select {
		case <-ctx.Done():
			return Definition{}, ErrIndexing
		case <-time.After(time.Duration(attempt+1) * 350 * time.Millisecond):
		}
	}
	return Definition{}, ErrIndexing
}
