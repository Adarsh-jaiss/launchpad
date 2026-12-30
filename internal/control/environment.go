package control

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"golang.org/x/crypto/nacl/box"
)

var ErrVariables = errors.New("use up to 32 unique service variables with uppercase names and values of 1 to 5,000 bytes. PORT, LAUNCHPAD_ and CLOUDFLARE_ are reserved")
var ErrSecretBusy = errors.New("wait for the current deployment or restore to finish before changing GitHub secrets")
var envName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

type Variable struct {
	Service int
	Name    string
}

// Secret values exist only in the incoming request and the sealed GitHub upload.
type SecretInput struct {
	Variable
	Value string `json:"-"`
}

func validVariable(v Variable, services int) bool {
	return v.Service >= 0 && v.Service < services && envName.MatchString(v.Name) && v.Name != "PORT" && !strings.HasPrefix(v.Name, "LAUNCHPAD_") && !strings.HasPrefix(v.Name, "CLOUDFLARE_")
}

func ParseSecrets(form url.Values, services int, remove bool) ([]SecretInput, error) {
	names := form["env_name"]
	if len(names) > cf.MaxVariables || len(names) != len(form["env_service"]) || (!remove && len(names) != len(form["env_value"])) || (remove && len(form["env_value"]) != 0) {
		return nil, ErrVariables
	}
	seen := map[Variable]bool{}
	var entries []SecretInput
	for i, name := range names {
		service, err := strconv.Atoi(form["env_service"][i])
		v := Variable{service, name}
		if err != nil || !validVariable(v, services) || seen[v] {
			return nil, ErrVariables
		}
		seen[v] = true
		input := SecretInput{Variable: v}
		if !remove {
			input.Value = form["env_value"][i]
			if input.Value == "" || len(input.Value) > 5000 || strings.ContainsRune(input.Value, 0) || !utf8.ValidString(input.Value) {
				return nil, ErrVariables
			}
		}
		entries = append(entries, input)
	}
	return entries, nil
}

const (
	secretPrefix    = "LAUNCHPAD_ENV_"
	deploymentToken = "LAUNCHPAD_CF_TOKEN"
)

// A new project must never inherit secrets from a previous connection even
// when the same repository, service position and key are reused.
func variablePrefix(policy string) string {
	return strings.ToUpper(strings.ReplaceAll(policy, "-", "")) + "_"
}

func (v Variable) suffix(policy string) string {
	return fmt.Sprintf("%s%d_%s", variablePrefix(policy), v.Service, v.Name)
}

// Variables asks GitHub for names only. Never render unrelated secrets.
func Variables(ctx context.Context, c *github.Client, repoID int64, policy string, services int) ([]Variable, error) {
	if !uuid.MatchString(policy) {
		return nil, ErrStale
	}
	page, res, err := c.Actions.ListEnvSecrets(ctx, int(repoID), cf.Environment, &github.ListOptions{PerPage: 100})
	if err != nil || res.NextPage != 0 || page == nil || page.TotalCount != len(page.Secrets) {
		return nil, ErrSecret
	}
	prefix := secretPrefix + variablePrefix(policy)
	var result []Variable
	hasToken := false
	for _, secret := range page.Secrets {
		if secret == nil {
			return nil, ErrSecret
		}
		if secret.Name == deploymentToken {
			hasToken = true
			continue
		}
		suffix, ok := strings.CutPrefix(secret.Name, prefix)
		if !ok {
			continue
		}
		n, name, ok := strings.Cut(suffix, "_")
		i, err := strconv.Atoi(n)
		v := Variable{i, name}
		if !ok || err != nil || !validVariable(v, services) || secret.Name != secretPrefix+v.suffix(policy) {
			return nil, ErrVariables
		}
		result = append(result, v)
	}
	// A missing environment token must not fall back to a repository secret.
	if !hasToken {
		return nil, ErrSecret
	}
	sort.Slice(result, func(i, j int) bool { return result[i].suffix(policy) < result[j].suffix(policy) })
	if len(result) > cf.MaxVariables {
		return nil, ErrVariables
	}
	return result, nil
}

func uploadSecrets(ctx context.Context, c *github.Client, repoID int64, values map[string]string) error {
	key, _, err := c.Actions.GetEnvPublicKey(ctx, int(repoID), cf.Environment)
	if err != nil || key.GetKeyID() == "" {
		return ErrSecret
	}
	raw, err := base64.StdEncoding.DecodeString(key.GetKey())
	if err != nil || len(raw) != 32 {
		return ErrSecret
	}
	encrypted := make([]*github.EncryptedSecret, 0, len(values))
	for name, value := range values {
		sealed, err := box.SealAnonymous(nil, []byte(value), (*[32]byte)(raw), rand.Reader)
		if err != nil {
			return ErrSecret
		}
		encrypted = append(encrypted, &github.EncryptedSecret{Name: name, KeyID: key.GetKeyID(), EncryptedValue: base64.StdEncoding.EncodeToString(sealed)})
	}
	// Bound parallel calls. Always wait for in-flight writes before enabling the policy.
	var wg sync.WaitGroup
	failures := make(chan error, len(encrypted))
	limit := make(chan struct{}, 3)
	for _, secret := range encrypted {
		limit <- struct{}{}
		wg.Go(func() {
			defer func() { <-limit }()
			if _, err := c.Actions.CreateOrUpdateEnvSecret(ctx, int(repoID), cf.Environment, secret); err != nil {
				failures <- ErrSecret
			}
		})
	}
	wg.Wait()
	if len(failures) > 0 {
		return ErrSecret
	}
	return nil
}

func cloudAdmin(u *auth.ContextUser, r gh.Repo) bool {
	return u.CloudflareEnabled() && !u.Preview && u.Role == "admin" && r.Admin && r.Push && !r.Archived && u.Connected[r.ID]
}

// MutateSecret allows service variable edits or a separately verified token rotation.
// A successful change takes effect on the next deployment.
func (s Service) MutateSecret(ctx context.Context, u *auth.ContextUser, r gh.Repo, policy, operation string, form url.Values) error {
	if !cloudAdmin(u, r) {
		return ErrDenied
	}
	wf, p, project, err := s.Project(ctx, r.ID)
	if err != nil {
		return err
	}
	if !p.Ready || p.ID != policy || project.Account != u.CloudflareAccount || p.FullName != r.FullName || p.Branch != r.DefaultBranch {
		return ErrStale
	}
	c := s.Client(ctx, u.OAuthToken)
	d, err := Inspect(ctx, c, r, wf)
	if err != nil || !p.Matches(d) || checkKit(ctx, c, r, d) != nil {
		return ErrKit
	}
	// GitHub resolves environment secrets when a job starts. Changes during
	// review could otherwise affect a request that was already approved.
	var busy bool
	err = s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM action_requests
 WHERE policy_id=$1 AND state IN ('queued','sending','accepted','running','unknown'))`, p.ID).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrSecretBusy
	}
	if operation == "rotate" {
		token := form.Get("token")
		if !validCloudToken(token) || len(form["token"]) != 1 || form.Has("env_name") || form.Has("env_service") || form.Has("env_value") {
			return ErrInvalid
		}
		subdomain, e := s.Edge.Subdomain(ctx, project.Account, token)
		if e != nil || subdomain != project.Subdomain {
			return ErrAccount
		}
		err = uploadSecrets(ctx, c, r.ID, map[string]string{deploymentToken: token})
	} else {
		err = changeVariable(ctx, c, r.ID, policy, len(project.Services), operation, form)
	}
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO audit_logs(actor_id,action,target,outcome) VALUES($1,$2,$3,'succeeded')`, u.ID, "workflow.secret."+operation, fmt.Sprintf("%d/%d", r.ID, wf))
	return err
}

func changeVariable(ctx context.Context, c *github.Client, repoID int64, policy string, services int, operation string, form url.Values) error {
	if form.Has("token") {
		return ErrInvalid
	}
	remove := operation == "remove"
	entries, err := ParseSecrets(form, services, remove)
	if err != nil || len(entries) != 1 || !slices.Contains([]string{"add", "replace", "remove"}, operation) {
		return ErrVariables
	}
	entry := entries[0]
	current, err := Variables(ctx, c, repoID, policy, services)
	if err != nil {
		return err
	}
	exists := slices.Contains(current, entry.Variable)
	if (operation == "add") == exists || (!exists && len(current) >= cf.MaxVariables) {
		return ErrConflict
	}
	name := secretPrefix + entry.suffix(policy)
	if remove {
		if _, err = c.Actions.DeleteEnvSecret(ctx, int(repoID), cf.Environment, name); err != nil {
			return ErrSecret
		}
	} else if err = uploadSecrets(ctx, c, repoID, map[string]string{name: entry.Value}); err != nil {
		return err
	}
	return nil
}
