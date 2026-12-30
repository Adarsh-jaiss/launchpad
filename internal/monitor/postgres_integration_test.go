package monitor

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/models"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/database"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Create a unique schema so parallel runs cannot see one another's deliveries.
func isolatedDB(t *testing.T) *database.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL tests")
	}
	ctx := t.Context()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{fmt.Sprintf("launchpad_test_%d", time.Now().UnixNano())}.Sanitize()
	if _, err = root.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		root.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer root.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := root.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := &database.DB{Pool: pool}
	for range 2 {
		if err := db.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.Ready(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestDurableProjection(t *testing.T) {
	ctx := t.Context()
	db := isolatedDB(t)
	store := Store{DB: db.Pool, OrgID: 1, Org: "acme", InstallationID: 5}
	if err := store.Bind(ctx); err != nil {
		t.Fatal(err)
	}
	other := store
	other.InstallationID = 6
	if err := other.Bind(ctx); err == nil {
		t.Fatal("changed installation accepted")
	}
	for range 2 {
		if code := delivery(store, "same", payload, true); code != 202 {
			t.Fatal(code)
		}
	}
	// A second worker, without any in-memory state, resumes at the persisted row.
	db.Pool.Reset()
	process := func() {
		t.Helper()
		if found, err := store.processOne(ctx); err != nil || !found {
			t.Fatalf("worker: found=%t err=%v", found, err)
		}
	}
	process()
	if found, err := store.processOne(ctx); found || err != nil {
		t.Fatal("duplicate job", err)
	}
	queued := strings.ReplaceAll(strings.ReplaceAll(payload, "completed", "queued"), "failure", "")
	if delivery(store, "late", queued, true) != 202 {
		t.Fatal("late event rejected")
	}
	process()
	rerun := strings.Replace(queued, `"run_attempt":1`, `"run_attempt":2`, 1)
	if delivery(store, "rerun", rerun, true) != 202 {
		t.Fatal("rerun rejected")
	}
	process()
	page, err := store.Runs(ctx, []int64{10}, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Runs) != 2 || page.Runs[1].Conclusion != "failure" || page.Runs[0].Attempt != 2 || page.Runs[0].Status != "queued" {
		t.Fatalf("attempts %+v", page.Runs)
	}
	empty, err := store.Runs(ctx, []int64{11}, Filter{})
	if err != nil || len(empty.Runs) != 0 {
		t.Fatalf("cross-repository exposure %+v, %v", empty, err)
	}
	before, err := store.Revision(ctx, []int64{10})
	if err != nil || before.IsZero() {
		t.Fatal("revision unavailable", err)
	}
	if _, err := db.Pool.Exec(ctx, `INSERT INTO webhook_events(delivery_id,event_type,payload,attempts)
 VALUES ('bad','workflow_run','{}',5)`); err != nil {
		t.Fatal(err)
	}
	process()
	var failed int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM webhook_events WHERE state='failed' AND attempts=6").Scan(&failed); err != nil || failed != 1 {
		t.Fatal("bounded retry failure", err)
	}
	if _, err := db.Pool.Exec(ctx, `INSERT INTO role_bindings VALUES (4,'viewer');
 INSERT INTO users(id,login,oauth_token) VALUES(4,'dev','encrypted');
 INSERT INTO sessions(id,user_id,expires_at) VALUES ('opaque',4,now()+interval '1 hour');
 DELETE FROM sessions WHERE user_id=4;`); err != nil {
		t.Fatal(err)
	}
	var audited int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_logs").Scan(&audited); err != nil || audited != 3 {
		t.Fatal("audit records", audited, err)
	}
	if _, err := db.Pool.Exec(ctx, "INSERT INTO schema_migrations(version) VALUES (42)"); err != nil {
		t.Fatal(err)
	}
	if db.Ready(ctx) == nil || db.Migrate(ctx) == nil {
		t.Fatal("incompatible schema allowed")
	}
}

type fakeGitHub func(*http.Request) (*http.Response, error)

func (f fakeGitHub) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReconcileAndCursor(t *testing.T) {
	ctx := t.Context()
	db := isolatedDB(t)
	store := Store{DB: db.Pool, OrgID: 1, Org: "acme", InstallationID: 5}
	if err := store.Bind(ctx); err != nil {
		t.Fatal(err)
	}
	installed := true
	client := github.NewClient(&http.Client{Transport: fakeGitHub(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/installation/repositories":
			body = `{"repositories":[{"id":10,"name":"web","owner":{"id":1,"login":"acme"}}]}`
			if !installed {
				body = `{"repositories":[]}`
			}
		case "/repos/acme/web/actions/workflows":
			body = `{"workflows":[{"id":1,"name":"CI","path":"ci.yml","state":"active"}]}`
		case "/repos/acme/web/actions/runs":
			var runs []string
			for n := 1; n <= 31; n++ {
				runs = append(runs, fmt.Sprintf(`{"id":%d,"workflow_id":1,"run_attempt":1,"name":"CI","status":"completed","conclusion":"failure","created_at":"2026-12-22T00:00:00Z","updated_at":"2026-12-22T01:00:00Z"}`, n))
			}
			body = `{"workflow_runs":[` + strings.Join(runs, ",") + `]}`
		default:
			t.Fatal(r.URL.Path)
		}
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	sync := func() {
		t.Helper()
		if err := store.sync(ctx, client, time.Now().Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	sync()
	page, err := store.Runs(ctx, []int64{10}, Filter{Search: "CI", Status: "failure"})
	if err != nil || len(page.Runs) != 30 || page.Next == "" {
		t.Fatal("first page", len(page.Runs), err)
	}
	filter, err := ParseFilter(url.Values{"cursor": {page.Next}})
	if err != nil {
		t.Fatal(err)
	}
	page, err = store.Runs(ctx, []int64{10}, filter)
	if err != nil || len(page.Runs) != 1 || page.Runs[0].ID != 1 {
		t.Fatal("second page", len(page.Runs), err)
	}
	installed = false
	sync()
	page, err = store.Runs(ctx, []int64{10}, Filter{})
	if err != nil || len(page.Runs) != 0 {
		t.Fatal("uninstalled repository still visible", err)
	}
}

func TestOAuthWorkspaceAndQueue(t *testing.T) {
	ctx := t.Context()
	db := isolatedDB(t)
	store := Store{DB: db.Pool, OAuth: true, Org: "GitHub", OrgID: -7}
	if err := store.Bind(ctx); err != nil {
		t.Fatal(err)
	}
	other := store
	other.OrgID = -8
	if other.Bind(ctx) == nil {
		t.Fatal("changed workspace allowed")
	}
	key := make([]byte, 32)
	encrypted, err := auth.EncryptToken("oauth", key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Pool.Exec(ctx, `INSERT INTO users(id,login,oauth_token) VALUES(7,'dev',$1)`, encrypted); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Pool.Exec(ctx, `INSERT INTO sessions(id,user_id,expires_at) VALUES('s',7,now()+interval '1 day');
 INSERT INTO tracked_repos(user_id,repo_owner,repo_name,repo_full_name,github_repo_id) VALUES(7,'org','web','org/web',3);`); err != nil {
		t.Fatal(err)
	}
	head, blob := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var writes atomic.Int32
	c := github.NewClient(&http.Client{Transport: fakeGitHub(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/repositories/3":
			body = `{"id":3,"name":"web","full_name":"org/web","owner":{"login":"org"},"default_branch":"main","permissions":{"pull":true,"push":true,"admin":true}}`
		case "/repos/org/web/actions/workflows/8":
			body = `{"name":"Build","id":8,"state":"active","path":".github/workflows/build.yml"}`
		case "/repos/org/web/branches/main":
			body = fmt.Sprintf(`{"name":"main","commit":{"sha":"%s"}}`, head)
		case "/repos/org/web/contents/.github/workflows/build.yml":
			body = fmt.Sprintf(`{"type":"file","path":".github/workflows/build.yml","sha":"%s","encoding":"base64","content":"%s"}`, blob, base64.StdEncoding.EncodeToString([]byte("on: workflow_dispatch")))
		case "/repos/org/web/actions/workflows/8/dispatches":
			writes.Add(1)
			body = `{"workflow_run_id":42}`
		case "/repos/org/web/actions/runs/42/attempts/1":
			body = fmt.Sprintf(`{"id":42,"repository":{"id":3},"workflow_id":8,"run_attempt":1,"event":"workflow_dispatch","head_sha":"%s","actor":{"id":7},"status":"completed","conclusion":"success"}`, head)
		default:
			t.Errorf("unexpected GitHub request %s", r.URL)
			return nil, errors.New("unexpected request")
		}
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	s := control.Service{DB: db.Pool, Key: key, Client: func(_ context.Context, token string) *github.Client {
		if token != "oauth" {
			t.Error("wrong user credential")
		}
		return c
	}}
	u := &auth.ContextUser{ID: 7, OAuthToken: "oauth", Role: "admin", Connected: map[int64]bool{3: true}}
	repo := gh.Repo{ID: 3, Owner: "org", Name: "web", FullName: "org/web", DefaultBranch: "main", Push: true, Admin: true}
	if err = s.ChangePolicy(ctx, u, repo, 8, "ci", head, blob, ""); err != nil {
		t.Fatal(err)
	}
	_, p, err := s.Review(ctx, c, repo, 8)
	if err != nil {
		t.Fatal(err)
	}
	cmd := control.Command{PolicyID: p.ID, Action: "dispatch", Head: head, Inputs: map[string]string{}, Reason: "test build"}
	clientKey := "abcdefghijklmnop"
	q, err := s.Submit(ctx, u, repo, 8, cmd, clientKey)
	if err != nil || q.State != "queued" {
		t.Fatal(q, err)
	}
	same, err := s.Submit(ctx, u, repo, 8, cmd, clientKey)
	if err != nil || q.ID != same.ID {
		t.Fatal("lost idempotency", err)
	}
	if _, err = s.Submit(ctx, u, repo, 8, cmd, clientKey+"2"); !errors.Is(err, control.ErrConflict) {
		t.Fatal("concurrent dispatch allowed", err)
	}
	cmd.Reason = "changed"
	if _, err = s.Submit(ctx, u, repo, 8, cmd, clientKey); !errors.Is(err, control.ErrConflict) {
		t.Fatal("key reuse", err)
	}
	work, stop := context.WithTimeout(ctx, 10*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); s.Work(work) }()
	defer func() { stop(); <-done }()
	for {
		if work.Err() != nil {
			t.Fatal("worker did not confirm run")
		}
		history, err := s.History(ctx, repo.ID, 8)
		if err != nil || len(history) != 1 {
			t.Fatal(history, err)
		}
		switch history[0].State {
		case "queued", "sending":
		case "accepted":
			if _, err = db.Pool.Exec(ctx, `UPDATE action_requests SET check_at=now() WHERE state='accepted'`); err != nil {
				t.Fatal(err)
			}
		case "succeeded":
			if writes.Load() != 1 || history[0].RunID != 42 {
				t.Fatal(history)
			}
			var n int
			if err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE request_id=$1`, q.ID).Scan(&n); err != nil || n != 4 {
				t.Fatal(n, err)
			}
			if _, err = db.Pool.Exec(ctx, "DELETE FROM role_bindings"); err != nil {
				t.Fatal(err)
			}
			if err = store.Bind(ctx); err != nil {
				t.Fatal(err)
			}
			if err = db.Pool.QueryRow(ctx, "SELECT count(*) FROM role_bindings").Scan(&n); err != nil || n != 0 {
				t.Fatal("regranted removed admin", err)
			}
			return
		default:
			t.Fatal(history)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestUserIntegrationsAndRollbackHistory(t *testing.T) {
	ctx := t.Context()
	db := isolatedDB(t)
	key := make([]byte, 32)
	encrypted, err := auth.EncryptToken("test", key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Pool.Exec(ctx, "INSERT INTO users(id,login,oauth_token) VALUES(7,'dev',$1),(8,'other',$1)", encrypted); err != nil {
		t.Fatal(err)
	}
	account := strings.Repeat("a", 32)
	_, err = db.Pool.Exec(ctx, `INSERT INTO role_bindings(github_user_id,role) VALUES(7,'admin'),(8,'viewer');
 INSERT INTO tracked_repos(user_id,repo_owner,repo_name,repo_full_name,github_repo_id)
 VALUES(7,'org','old','org/old',3),(8,'org','web','org/web',3);
 INSERT INTO workflow_policies(repo_id,workflow_id,full_name,branch,path,blob,kind,approved_by,project)
 VALUES(3,42,'org/web','main','rollback.yml','blob','migration',7,NULL),
 (3,43,'org/web','main','deploy.yml','blob','cloudflare',7,'{"account":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}');
 INSERT INTO action_requests(actor_id,connection_id,repo_id,workflow_id,policy_id,client_key,action,head_sha,command,state)
 SELECT 7,1,3,workflow_id,id,kind,CASE WHEN kind='migration' THEN 'plan' ELSE 'restore' END,'head',
 '{"Expected":"42","Target":"41","Reason":"staging test"}','succeeded' FROM workflow_policies;`)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		err = models.NewTrackedRepoStore(db.Pool).AddMany(ctx, 7, []models.TrackedRepo{{RepoID: 3, RepoOwner: "org", RepoName: "web"}, {RepoID: 4, RepoOwner: "org", RepoName: "revoked"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	access := auth.Access{DB: db.Pool, OAuth: true, Client: func(context.Context, string) *github.Client {
		return github.NewClient(&http.Client{Transport: fakeGitHub(func(r *http.Request) (*http.Response, error) {
			body := `[{"id":3,"name":"web","full_name":"org/web","owner":{"login":"org"}}]`
			return &http.Response{Request: r, StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})
	}}
	s := control.Service{DB: db.Pool}
	s.Edge.Transport = fakeGitHub(func(r *http.Request) (*http.Response, error) {
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"success":true,"result":{"subdomain":"sample"}}`))}, nil
	})
	check := func(id int64, want bool) *auth.ContextUser {
		t.Helper()
		u, err := access.ResolveUser(ctx, id, key)
		if err != nil || u.CloudflareEnabled() != want || len(u.Tracked) != 1 || u.Tracked[0].RepoFullName != "org/web" {
			t.Fatal("user scope", err)
		}
		events, err := s.Rollbacks(ctx, u, 0)
		if err != nil || len(events) == 0 || events[0].From != "42" || events[0].To != "41" || want && len(events) != 2 || !want && (len(events) != 1 || events[0].Action != "plan") {
			t.Fatal("rollback scope", events, err)
		}
		return u
	}
	dev := check(7, false)
	if err = s.SetCloudflare(ctx, dev, account, "account-verification-fixture"); err != nil {
		t.Fatal(err)
	}
	dev = check(7, true)
	check(8, false)
	if err = s.SetCloudflare(ctx, dev, "", ""); err != nil {
		t.Fatal(err)
	}
	check(7, false)
}
