package control

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
	"golang.org/x/crypto/nacl/box"
)

func TestParseSecrets(t *testing.T) {
	form := url.Values{"env_service": {"0", "1"}, "env_name": {"DB_URL", "DB_URL"}, "env_value": {"value", "other"}}
	entries, err := ParseSecrets(form, 2, false)
	if err != nil || len(entries) != 2 {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(entries); strings.Contains(string(data), "value") {
		t.Fatal("plaintext serialized")
	}
	for _, name := range []string{"", "db_url", "PORT", "LAUNCHPAD_CF_TOKEN", "CLOUDFLARE_API_TOKEN", "BAD-KEY", "BAD\nKEY", strings.Repeat("A", 65)} {
		form["env_name"][0] = name
		if _, err := ParseSecrets(form, 2, false); err == nil {
			t.Fatal(name)
		}
	}
	form["env_name"][0] = "DB_URL"
	form["env_service"][0] = "1"
	if _, err := ParseSecrets(form, 2, false); err == nil {
		t.Fatal("duplicate")
	}
	form["env_service"][0] = "9"
	if _, err := ParseSecrets(form, 2, false); err == nil {
		t.Fatal("service out of scope")
	}
	if _, err := ParseSecrets(form, 2, true); err == nil {
		t.Fatal("delete accepts value")
	}
}

func TestInstallAndManageProject(t *testing.T) {
	for _, scenario := range []string{"complete", "partial write", "missing token", "missing variable"} {
		t.Run(scenario, func(t *testing.T) { exerciseInstall(t, scenario) })
	}
}

func exerciseInstall(t *testing.T, scenario string) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	_, _, r := fixture()
	r.Admin = true
	r.DefaultBranch = "release"
	account := strings.Repeat("a", 32)
	u := &auth.ContextUser{ID: 7, Role: "admin", WorkflowAccess: true, CloudflareAccount: account, Connected: map[int64]bool{r.ID: true}}
	p := cf.Project{Name: "lp-3-app", Account: account, Services: []cf.Service{{Directory: ".", Prefix: "/", Port: 8080, Health: "/healthz"}}}
	secret := "fixture-value-never-in-workflow"
	token := "fixture-api-token-never-in-workflow"
	form := url.Values{"token": {token}, "head": {head}, "branch": {"release"}, "review": {"on"}, "env_service": {"0"}, "env_name": {"DB_URL"}, "env_value": {secret}}
	public, private, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	files := cf.Scripts()
	files[cf.Workflow] = cf.WorkflowSource()
	saved := map[string]string{}
	expectedName := secretPrefix + Variable{0, "DB_URL"}.suffix(policyID)
	cur := head
	next := strings.Repeat("c", 40)
	installed, dispatched, environment := 0, 0, false
	var mutex sync.Mutex
	githubAPI := transport(func(req *http.Request) (*http.Response, error) {
		mutex.Lock()
		defer mutex.Unlock()
		var raw []byte
		if req.Body != nil {
			raw, _ = io.ReadAll(req.Body)
		}
		if strings.Contains(string(raw), token) || strings.Contains(string(raw), secret) {
			t.Error("unsealed value in GitHub request")
		}
		route := req.URL.Path
		switch {
		case route == "/repositories/3":
			return response(req, 200, `{"id":3,"full_name":"org/app","default_branch":"release","permissions":{"admin":true,"push":true}}`)
		case route == "/repos/org/app/branches/release":
			return response(req, 200, fmt.Sprintf(`{"name":"release","protected":true,"commit":{"sha":"%s","commit":{"tree":{"sha":"%s"}}}}`, cur, blob))
		case route == "/repos/org/app/git/trees/"+blob:
			return response(req, 200, fmt.Sprintf(`{"sha":"%s","tree":[{"type":"blob","path":"Dockerfile","mode":"100644"}]}`, blob))
		case route == "/graphql":
			var v struct {
				Variables struct {
					Input struct {
						Branch          struct{ RepositoryNameWithOwner, BranchName string }
						ExpectedHeadOid string
						FileChanges     struct {
							Additions []struct{ Path, Contents string }
						}
					}
				}
			}
			if json.Unmarshal(raw, &v) != nil {
				t.Error("invalid mutation")
			}
			in := v.Variables.Input
			if in.ExpectedHeadOid != head || in.Branch.RepositoryNameWithOwner != "org/app" || in.Branch.BranchName != "release" || len(in.FileChanges.Additions) != 4 {
				t.Error("wrong commit target")
			}
			for _, file := range in.FileChanges.Additions {
				content, e := base64.StdEncoding.DecodeString(file.Contents)
				if e != nil || string(content) != files[file.Path] || len(content) == 0 {
					t.Error("non-kit file")
				}
			}
			installed++
			cur = next
			return response(req, 200, fmt.Sprintf(`{"data":{"createCommitOnBranch":{"commit":{"oid":"%s"}}}}`, cur))
		case route == "/repos/org/app/environments/launchpad-cloudflare":
			if req.Method == "PUT" {
				if environment || !strings.Contains(string(raw), `"protected_branches":true`) {
					t.Error("environment overwritten")
				}
				environment = true
			}
			if !environment {
				return response(req, 404, `{}`)
			}
			return response(req, 200, `{"name":"launchpad-cloudflare","deployment_branch_policy":{"protected_branches":true}}`)
		case strings.HasPrefix(route, "/repos/org/app/contents/"):
			name := strings.TrimPrefix(route, "/repos/org/app/contents/")
			if req.URL.Query().Get("ref") != cur {
				t.Error("unpinned read")
			}
			return response(req, 200, fmt.Sprintf(`{"path":"%s","sha":"%s","type":"file","encoding":"base64","content":"%s"}`, name, blob, base64.StdEncoding.EncodeToString([]byte(files[name]))))
		case strings.HasSuffix(route, "/dispatches"):
			dispatched++
			if !strings.Contains(string(raw), next) || !strings.Contains(string(raw), variablePrefix(policyID)+"0_DB_URL") {
				t.Error("workflow inputs missing revision or secret name")
			}
			return response(req, 200, `{"workflow_run_id":808}`)
		case strings.HasPrefix(route, "/repos/org/app/actions/workflows/"):
			return response(req, 200, `{"id":11,"name":"Staging","path":".github/workflows/launchpad-cloudflare.yml","state":"active"}`)
		case strings.HasSuffix(route, "/secrets/public-key"):
			return response(req, 200, `{"key_id":"kid","key":"`+base64.StdEncoding.EncodeToString(public[:])+`"}`)
		case strings.HasSuffix(route, "/secrets"):
			secrets := []map[string]string{{"name": "OTHER_SECRET"}, {"name": "LAUNCHPAD_ENV_FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF_0_OLD"}}
			for k := range saved {
				if scenario == "missing token" && k == deploymentToken || scenario == "missing variable" && k == expectedName {
					continue
				}
				secrets = append(secrets, map[string]string{"name": k})
			}
			body, _ := json.Marshal(map[string]any{"total_count": len(secrets), "secrets": secrets})
			return response(req, 200, string(body))
		case strings.Contains(route, "/secrets/"):
			_, k, _ := strings.Cut(route, "/secrets/")
			if !environment || (k != expectedName && k != "LAUNCHPAD_CF_TOKEN") {
				t.Error("incorrect secret target")
			}
			if req.Method == "DELETE" {
				delete(saved, k)
				return response(req, 204, "")
			}
			if scenario == "partial write" && k == expectedName {
				return response(req, 403, `{}`)
			}
			var payload github.EncryptedSecret
			if json.Unmarshal(raw, &payload) != nil || payload.KeyID != "kid" {
				t.Error("missing key ID")
			}
			ciphertext, _ := base64.StdEncoding.DecodeString(payload.EncryptedValue)
			decoded, ok := box.OpenAnonymous(nil, ciphertext, public, private)
			if !ok {
				t.Error("invalid GitHub secret")
			}
			saved[k] = string(decoded)
			return response(req, 204, "")
		default:
			t.Errorf("unexpected call %s %s", req.Method, route)
			return response(req, 500, `{}`)
		}
	})
	c := github.NewClient(&http.Client{Transport: githubAPI})
	s := Service{DB: db, Client: func(context.Context, string) *github.Client { return c }}
	s.Edge.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") == "Bearer fixture-mismatched-account" {
			return response(req, 200, `{"success":true,"result":{"subdomain":"different"}}`)
		}
		return response(req, 200, `{"success":true,"result":{"subdomain":"staging"}}`)
	})
	existing := func() {
		db.ExpectQuery("SELECT workflow_id,id::text").WithArgs(r.ID).WillReturnRows(db.NewRows([]string{"workflow", "id", "kind", "repo", "branch", "path", "blob", "project", "ready"}).AddRow(int64(11), policyID, "cloudflare", r.FullName, r.DefaultBranch, cf.Workflow, blob, p, true))
	}
	policy := func() {
		db.ExpectQuery("SELECT id::text,kind").WithArgs(r.ID, int64(11)).WillReturnRows(db.NewRows([]string{"id", "kind", "repo", "branch", "path", "blob"}).AddRow(policyID, "cloudflare", r.FullName, r.DefaultBranch, cf.Workflow, blob))
		existing()
	}
	db.ExpectQuery("SELECT workflow_id,id::text").WithArgs(r.ID).WillReturnError(pgx.ErrNoRows)
	p.Subdomain = "staging"
	db.ExpectQuery("INSERT INTO workflow_policies").WithArgs(r.ID, int64(11), r.FullName, r.DefaultBranch, cf.Workflow, blob, u.ID, p).WillReturnRows(db.NewRows([]string{"id"}).AddRow(policyID))
	if scenario != "complete" {
		db.ExpectExec("UPDATE workflow_policies SET revoked_by").WithArgs(policyID, u.ID).WillReturnResult(pgxmock.NewResult("UPDATE", 1))
		q, err := s.InstallAndDeploy(ctx, u, r, p, form)
		if err != ErrSecret || q.ID != "" || dispatched != 0 || installed != 1 || saved[deploymentToken] != token {
			t.Fatal("partial secret upload did not stop deployment", err)
		}
		if err = db.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		return
	}
	db.ExpectExec("UPDATE workflow_policies SET cloud_ready=true").WithArgs(policyID).WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	db.ExpectQuery("SELECT .* FROM action_requests a WHERE actor_id").WithArgs(u.ID, r.ID, "setup-"+policyID).WillReturnError(pgx.ErrNoRows)
	db.ExpectQuery("SELECT id FROM tracked_repos").WithArgs(u.ID, r.ID).WillReturnRows(db.NewRows([]string{"id"}).AddRow(int64(9)))
	policy()
	cmd := Command{Action: "deploy", Head: next, PolicyID: policyID, Reason: "Initial staging deployment from Launchpad", Inputs: map[string]string{}}
	db.ExpectQuery("INSERT INTO action_requests").WithArgs(u.ID, r.ID, int64(11), int64(9), "setup-"+policyID, "deploy", next, cmd, policyID, nil, int64(0), 0).WillReturnRows(db.NewRows(strings.Split(fields, ",")).AddRow(planID, u.ID, r.ID, int64(11), int64(9), cmd, "queued", "", int64(0), 0, time.Now()))
	q, err := s.InstallAndDeploy(ctx, u, r, p, form)
	if err != nil {
		t.Fatal(err, db.ExpectationsWereMet())
	}
	if q.State != "queued" || installed != 1 || saved["LAUNCHPAD_CF_TOKEN"] != token || saved[expectedName] != secret {
		t.Fatal("setup failed")
	}
	policy()
	definition, _, err := s.preflight(ctx, c, r, u.Role, account, q)
	if err != nil {
		t.Fatal(err)
	}
	state, _ := send(ctx, c, r, definition, &q, 0)
	if state != "accepted" || q.RunID != 808 || dispatched != 1 {
		t.Fatal("dispatch failed")
	}
	edit := func(busy bool) {
		existing()
		db.ExpectQuery("SELECT EXISTS").WithArgs(policyID).WillReturnRows(db.NewRows([]string{"busy"}).AddRow(busy))
	}
	edit(true)
	if err = s.MutateSecret(ctx, u, r, policyID, "remove", url.Values{"env_service": {"0"}, "env_name": {"DB_URL"}}); err != ErrSecretBusy || saved[expectedName] != secret {
		t.Fatal("changed secrets while deployment pending", err)
	}
	for _, op := range []string{"replace", "remove", "add"} {
		edit(false)
		db.ExpectExec("INSERT INTO audit_logs").WithArgs(u.ID, "workflow.secret."+op, "3/11").WillReturnResult(pgxmock.NewResult("INSERT", 1))
		change := url.Values{"env_service": {"0"}, "env_name": {"DB_URL"}}
		if op != "remove" {
			change.Set("env_value", "replacement")
		}
		if err = s.MutateSecret(ctx, u, r, policyID, op, change); err != nil {
			t.Fatal(err)
		}
		if (op == "remove") != (saved[expectedName] == "") || saved["LAUNCHPAD_CF_TOKEN"] != token {
			t.Fatal("unexpected secret change")
		}
	}
	edit(false)
	if err = s.MutateSecret(ctx, u, r, policyID, "rotate", url.Values{"token": {"fixture-mismatched-account"}}); err != ErrAccount || saved[deploymentToken] != token {
		t.Fatal("token for different subdomain accepted", err)
	}
	edit(false)
	db.ExpectExec("INSERT INTO audit_logs").WithArgs(u.ID, "workflow.secret.rotate", "3/11").WillReturnResult(pgxmock.NewResult("INSERT", 1))
	if err = s.MutateSecret(ctx, u, r, policyID, "rotate", url.Values{"token": {"fixture-new-deployment-token"}}); err != nil || saved[deploymentToken] != "fixture-new-deployment-token" || saved[expectedName] != "replacement" {
		t.Fatal("token rotation failed", err)
	}
	if err = db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPublishStopsBeforeAnyWrite(t *testing.T) {
	_, _, repo := fixture()
	p := cf.Project{Services: []cf.Service{{Directory: "."}}}
	for _, tc := range []struct {
		name string
		want error
	}{
		{"wrong repository", ErrDenied}, {"branch changed", ErrStale}, {"unprotected", ErrBranch},
		{"missing Dockerfile", ErrDockerfile}, {"different file", ErrFileConflict}, {"symlink", ErrFileConflict}, {"truncated", ErrPublish},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := github.NewClient(&http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
				if req.Method != "GET" {
					t.Fatal("unexpected write", req.URL.Path)
				}
				switch req.URL.Path {
				case "/repositories/3":
					id := 3
					if tc.name == "wrong repository" {
						id = 9
					}
					return response(req, 200, fmt.Sprintf(`{"id":%d,"full_name":"org/app","default_branch":"main","permissions":{"admin":true,"push":true}}`, id))
				case "/repos/org/app/branches/main":
					return response(req, 200, fmt.Sprintf(`{"name":"main","protected":%t,"commit":{"sha":"%s","commit":{"tree":{"sha":"%s"}}}}`, tc.name != "unprotected", head, blob))
				case "/repos/org/app/git/trees/" + blob:
					entries := []map[string]string{{"path": "Dockerfile", "type": "blob", "mode": "100644"}}
					switch tc.name {
					case "missing Dockerfile":
						entries = nil
					case "different file":
						entries = append(entries, map[string]string{"path": cf.Workflow, "type": "blob", "mode": "100644"})
					case "symlink":
						entries = append(entries, map[string]string{"path": "cloudflare", "type": "blob", "mode": "120000"})
					}
					body, _ := json.Marshal(map[string]any{"sha": blob, "tree": entries, "truncated": tc.name == "truncated"})
					return response(req, 200, string(body))
				case "/repos/org/app/contents/" + cf.Workflow:
					return response(req, 200, fmt.Sprintf(`{"path":"%s","type":"file","content":"custom"}`, cf.Workflow))
				default:
					t.Fatal("unexpected request", req.URL.Path)
					return nil, nil
				}
			})})
			reviewed := head
			if tc.name == "branch changed" {
				reviewed = blob
			}
			if _, err := publishKit(t.Context(), c, repo, p, reviewed); err != tc.want {
				t.Fatal(err)
			}
		})
	}
}

func TestEnvironmentKeepsExistingProtection(t *testing.T) {
	_, _, repo := fixture()
	c := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" {
			t.Fatal("overwrote existing rules")
		}
		return response(r, 200, `{"name":"launchpad-cloudflare","deployment_branch_policy":{"custom_branch_policies":true}}`)
	})})
	if err := ensureEnvironment(t.Context(), c, repo); err != ErrEnvironment {
		t.Fatal(err)
	}
}
