package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/database"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/models"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
)

// Access resolves platform roles independently of GitHub's repository permissions.
type Access struct {
	OAuth                 bool
	DB                    database.Pool
	Org                   string
	OrgID, InstallationID int64
	Client                func(context.Context, string) *github.Client
}

// ErrDenied includes missing bindings and inactive memberships.
var ErrDenied = errors.New("access denied")

// Resolve fails closed on incomplete pagination or an inaccessible installation.
func (a Access) Resolve(ctx context.Context, id int64, token string) (string, []gh.Repo, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var role string
	err := a.DB.QueryRow(ctx, "SELECT role FROM role_bindings WHERE github_user_id=$1", id).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrDenied
	}
	if err != nil {
		return "", nil, err
	}
	return a.repositories(ctx, token, role)
}

// ResolveUser loads local authorization and preferences together. GitHub still
// decides repository visibility on every request, including after a rename.
func (a Access) ResolveUser(ctx context.Context, id int64, key []byte) (*ContextUser, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u := &ContextUser{ID: id}
	var encrypted string
	var ids []int64
	err := a.DB.QueryRow(ctx, `SELECT u.login, coalesce(u.name,''), coalesce(u.avatar_url,''), u.oauth_token,
 b.role, coalesce(u.cloudflare_account,''), coalesce('workflow'=ANY(string_to_array(u.token_scope,',')),false), ARRAY(
 SELECT github_repo_id FROM tracked_repos WHERE user_id=u.id AND github_repo_id IS NOT NULL ORDER BY added_at DESC,id DESC)
 FROM users u JOIN role_bindings b ON b.github_user_id=u.id WHERE u.id=$1`, id).
		Scan(&u.Login, &u.Name, &u.AvatarURL, &encrypted, &u.Role, &u.CloudflareAccount, &u.WorkflowAccess, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDenied
	}
	if err != nil {
		return nil, err
	}
	u.OAuthToken, err = DecryptToken(encrypted, key)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	_, u.Repositories, err = a.repositories(ctx, u.OAuthToken, u.Role)
	u.githubTime = time.Since(start)
	if err != nil {
		return nil, err
	}
	if a.OAuth {
		u.Connected = make(map[int64]bool, len(ids))
	}
	byID := make(map[int64]gh.Repo, len(u.Repositories))
	for _, repo := range u.Repositories {
		byID[repo.ID] = repo
	}
	for _, id := range ids {
		if repo, ok := byID[id]; ok {
			if a.OAuth {
				u.Connected[id] = true
			}
			u.Tracked = append(u.Tracked, models.TrackedRepo{UserID: u.ID, RepoID: id, RepoOwner: repo.Owner, RepoName: repo.Name, RepoFullName: repo.FullName})
		}
	}
	return u, nil
}

func (a Access) repositories(ctx context.Context, token, role string) (string, []gh.Repo, error) {
	client := a.Client(ctx, token)
	if a.OAuth {
		var repos []gh.Repo
		opts := &github.RepositoryListByAuthenticatedUserOptions{ListOptions: github.ListOptions{Page: 1, PerPage: 100}}
		for {
			list, resp, err := client.Repositories.ListByAuthenticatedUser(ctx, opts)
			if err != nil {
				return "", nil, accessError(resp, err)
			}
			for _, repo := range list {
				if repo.GetID() > 0 && repo.GetOwner().GetLogin() != "" && repo.GetName() != "" {
					repos = append(repos, gh.RepoFromGitHub(repo))
				}
			}
			if resp.NextPage == 0 {
				return role, repos, nil
			}
			if resp.NextPage <= opts.Page {
				return "", nil, errors.New("invalid GitHub pagination")
			}
			opts.Page = resp.NextPage
		}
	}
	membership, resp, err := client.Organizations.GetOrgMembership(ctx, "", a.Org)
	if err != nil {
		return "", nil, accessError(resp, err)
	}
	if membership.GetState() != "active" || membership.GetOrganization().GetID() != a.OrgID {
		return "", nil, ErrDenied
	}
	repos := make([]gh.Repo, 0)
	for opts := (&github.ListOptions{Page: 1, PerPage: 100}); ; {
		list, resp, err := client.Apps.ListUserRepos(ctx, a.InstallationID, opts)
		if err != nil {
			return "", nil, accessError(resp, err)
		}
		for _, repo := range list.Repositories {
			if repo.GetOwner().GetID() == a.OrgID && strings.EqualFold(repo.GetOwner().GetLogin(), a.Org) && repo.GetID() > 0 {
				repos = append(repos, gh.RepoFromGitHub(repo))
			}
		}
		if resp.NextPage == 0 {
			break
		}
		if resp.NextPage <= opts.Page {
			return "", nil, errors.New("invalid GitHub pagination")
		}
		opts.Page = resp.NextPage
	}
	return role, repos, nil
}

func accessError(resp *github.Response, err error) error {
	var primary *github.RateLimitError
	var secondary *github.AbuseRateLimitError
	if errors.As(err, &primary) || errors.As(err, &secondary) {
		return err
	}
	if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404) {
		return ErrDenied
	}
	return err
}

const repositoryKey contextKey = "repository"

// Repository returns the canonical repository verified by RequireRepository.
func Repository(ctx context.Context) gh.Repo {
	repo, _ := ctx.Value(repositoryKey).(gh.Repo)
	return repo
}

// RequireRepository checks both path components against the fresh per-request scope.
func RequireRepository(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := UserFromContext(r.Context())
		if user == nil {
			http.Error(w, "authentication required", 401)
			return
		}
		for _, repo := range user.Repositories {
			if strings.EqualFold(repo.Owner, r.PathValue("owner")) && strings.EqualFold(repo.Name, r.PathValue("name")) {
				r.SetPathValue("owner", repo.Owner)
				r.SetPathValue("name", repo.Name)
				next(w, r.WithContext(context.WithValue(r.Context(), repositoryKey, repo)))
				return
			}
		}
		http.Error(w, "repository access denied", http.StatusForbidden)
	}
}

// SameOrigin requires the configured browser origin on cookie-authenticated writes.
func SameOrigin(origin string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != origin || origin == "" {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}
