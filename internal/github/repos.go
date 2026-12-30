package github

import (
	"context"
	"time"

	"github.com/google/go-github/v60/github"
)

// Repo contains only the public metadata used in authorized responses.
type Repo struct {
	Push          bool       `json:"can_push"`
	Admin         bool       `json:"admin"`
	ID            int64      `json:"id"`
	Owner         string     `json:"owner"`
	Name          string     `json:"name"`
	FullName      string     `json:"full_name"`
	Description   string     `json:"description"`
	Private       bool       `json:"private"`
	HTMLURL       string     `json:"html_url"`
	DefaultBranch string     `json:"default_branch"`
	Visibility    string     `json:"visibility"`
	Archived      bool       `json:"archived"`
	PushedAt      *time.Time `json:"pushed_at"`
}

func GetRepo(ctx context.Context, client *github.Client, owner, name string) (*Repo, error) {
	r, _, err := client.Repositories.Get(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	repo := RepoFromGitHub(r)
	return &repo, nil
}

// RepoFromGitHub preserves the immutable ID through renames.
func RepoFromGitHub(r *github.Repository) Repo {
	var pushedAt *time.Time
	if r.PushedAt != nil {
		pushedAt = &r.PushedAt.Time
	}
	return Repo{
		Push: r.GetPermissions()["push"], Admin: r.GetPermissions()["admin"],
		ID:            r.GetID(),
		DefaultBranch: r.GetDefaultBranch(), Visibility: r.GetVisibility(), Archived: r.GetArchived(), PushedAt: pushedAt,
		Owner:       r.GetOwner().GetLogin(),
		Name:        r.GetName(),
		FullName:    r.GetFullName(),
		Description: r.GetDescription(),
		Private:     r.GetPrivate(),
		HTMLURL:     r.GetHTMLURL(),
	}
}
