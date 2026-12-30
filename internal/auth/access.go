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
	"golang.org/x/sync/errgroup"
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

// AuthorizeLogin runs after GitHub has authenticated the token and returned its
// user ID. Repository discovery belongs to the picker after the redirect.
func (a Access) AuthorizeLogin(ctx context.Context, id int64, token string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var role string
	err := a.DB.QueryRow(ctx, "SELECT role FROM role_bindings WHERE github_user_id=$1", id).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDenied
	}
	if err != nil || a.OAuth {
		return err
	}
	_, err = a.repositories(ctx, token)
	return err
}

var ErrSession = errors.New("missing or expired session")

// ResolveSession checks expiry, role, credential and connections in a single
// database snapshot. GitHub access is still checked on every request.
func (a Access) ResolveSession(ctx context.Context, sessionID string, key []byte, connectedOnly bool) (*ContextUser, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u := &ContextUser{}
	var encrypted string
	var ids []int64
	err := a.DB.QueryRow(ctx, `SELECT u.id,u.login, coalesce(u.name,''), coalesce(u.avatar_url,''), u.oauth_token,
 coalesce(b.role,''), ARRAY(
 SELECT github_repo_id FROM tracked_repos WHERE user_id=u.id AND github_repo_id IS NOT NULL ORDER BY added_at DESC,id DESC)
 FROM sessions s JOIN users u ON u.id=s.user_id LEFT JOIN role_bindings b ON b.github_user_id=u.id
 WHERE s.id=$1 AND s.expires_at>now()`, sessionID).
		Scan(&u.ID, &u.Login, &u.Name, &u.AvatarURL, &encrypted, &u.Role, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSession
	}
	if err != nil {
		return nil, err
	}
	if u.Role == "" {
		return nil, ErrDenied
	}
	u.OAuthToken, err = DecryptToken(encrypted, key)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	if a.OAuth && connectedOnly && len(ids) <= 3 {
		u.Repositories, err = a.connectedRepositories(ctx, u, ids)
	} else {
		u.Repositories, err = a.repositories(ctx, u.OAuthToken)
	}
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

// For a small workspace we can resolve the immutable IDs in parallel. An
// arbitrary public repository is readable by anyone, so fall back to the
// user's affiliation list unless GitHub confirms current write access.
func (a Access) connectedRepositories(ctx context.Context, u *ContextUser, ids []int64) ([]gh.Repo, error) {
	c := a.Client(ctx, u.OAuthToken)
	if len(ids) == 0 {
		viewer, res, err := c.Users.Get(ctx, "")
		if err != nil {
			return nil, accessError(res, err)
		}
		if viewer.GetID() != u.ID {
			return nil, ErrDenied
		}
		return nil, nil
	}
	results := make([]*github.Repository, len(ids))
	group, work := errgroup.WithContext(ctx)
	for i, id := range ids {
		group.Go(func() error {
			repo, res, err := c.Repositories.GetByID(work, id)
			if err != nil {
				if res != nil && res.StatusCode == http.StatusNotFound {
					return nil
				}
				return accessError(res, err)
			}
			if id <= 0 || repo.GetID() != id || repo.GetOwner().GetLogin() == "" || repo.GetName() == "" || repo.GetFullName() != repo.GetOwner().GetLogin()+"/"+repo.GetName() {
				return ErrDenied
			}
			results[i] = repo
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	repos := make([]gh.Repo, 0, len(ids))
	for _, r := range results {
		if r == nil {
			continue
		}
		if !r.GetPermissions()["push"] || !r.GetPermissions()["pull"] {
			return oauthRepositories(ctx, c)
		}
		repos = append(repos, gh.RepoFromGitHub(r))
	}
	return repos, nil
}

// Fetch only pages GitHub has advertised. Validate the next link on every
// page and reassemble in order. Never return a partial permission list.
func oauthRepositories(ctx context.Context, client *github.Client) ([]gh.Repo, error) {
	type page struct {
		repos      []gh.Repo
		next, last int
	}
	var repos []gh.Repo
	for first, count := 1, 1; ; {
		pages := make([]page, count)
		group, work := errgroup.WithContext(ctx)
		for i := range pages {
			group.Go(func() error {
				n := first + i
				opts := &github.RepositoryListByAuthenticatedUserOptions{ListOptions: github.ListOptions{Page: n, PerPage: 100}}
				list, res, err := client.Repositories.ListByAuthenticatedUser(work, opts)
				if err != nil {
					return accessError(res, err)
				}
				if res.NextPage != 0 && res.NextPage != n+1 {
					return errors.New("invalid GitHub pagination")
				}
				pages[i].next, pages[i].last = res.NextPage, res.LastPage
				for _, repo := range list {
					if repo.GetID() > 0 && repo.GetOwner().GetLogin() != "" && repo.GetName() != "" {
						pages[i].repos = append(pages[i].repos, gh.RepoFromGitHub(repo))
					}
				}
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return nil, err
		}
		for _, p := range pages {
			repos = append(repos, p.repos...)
			if p.next == 0 {
				return repos, nil
			}
		}
		tail := pages[len(pages)-1]
		first = tail.next
		count = min(3, max(1, tail.last-first+1))
	}
}

func (a Access) repositories(ctx context.Context, token string) ([]gh.Repo, error) {
	client := a.Client(ctx, token)
	if a.OAuth {
		return oauthRepositories(ctx, client)
	}
	membership, resp, err := client.Organizations.GetOrgMembership(ctx, "", a.Org)
	if err != nil {
		return nil, accessError(resp, err)
	}
	if membership.GetState() != "active" || membership.GetOrganization().GetID() != a.OrgID {
		return nil, ErrDenied
	}
	repos := make([]gh.Repo, 0)
	for opts := (&github.ListOptions{Page: 1, PerPage: 100}); ; {
		list, resp, err := client.Apps.ListUserRepos(ctx, a.InstallationID, opts)
		if err != nil {
			return nil, accessError(resp, err)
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
			return nil, errors.New("invalid GitHub pagination")
		}
		opts.Page = resp.NextPage
	}
	return repos, nil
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
