package monitor

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

func exampleService() ServiceSpec {
	return ServiceSpec{Slug: "payments-api", Name: "Payments API", Team: "Payments", Directory: "services/payments.v2", DashboardURL: "https://example.org/metrics", WorkflowID: 42}
}

func TestRegistryValidation(t *testing.T) {
	spec := exampleService()
	if err := spec.Validate([]string{"staging", "us-east/production"}); err != nil {
		t.Fatal(err)
	}
	for _, envs := range [][]string{{"test", "Test"}, {""}, {"\nstaging"}, {"staging,other"}, make([]string, 11)} {
		if spec.Validate(envs) == nil {
			t.Errorf("accepted environments %v", envs)
		}
	}
	for _, path := range []string{"../shared", "./app", "a/../../other", "a/b/", "/etc", "a//b", "x\\file"} {
		v := spec
		v.Directory = path
		if v.Validate(nil) == nil {
			t.Errorf("accepted directory %q", path)
		}
	}
	for _, link := range []string{"javascript:alert(1)", "http://host", "https://user:secret@host/", "https://host/?token=1", "https://host/#private", "//host", "https:///x"} {
		v := spec
		v.DashboardURL = link
		if v.Validate(nil) == nil {
			t.Errorf("accepted unsafe observability URL %q", link)
		}
	}
	for _, slug := range []string{"Bad", "-bad", "bad-", "/service", "x\ny", strings.Repeat("x", 64)} {
		v := spec
		v.Slug = slug
		if v.Validate(nil) == nil {
			t.Errorf("accepted slug %q", slug)
		}
	}
	if !(Environment{}).Stale() {
		t.Fatal("missing sync marked fresh")
	}
	now := time.Now()
	if (Environment{Synced: &now}).Stale() || !(Environment{Synced: &now, Failure: "failed"}).Stale() {
		t.Fatal("staleness state")
	}
}

func TestRegistryGuards(t *testing.T) {
	u := &auth.ContextUser{ID: 2, Role: "admin", Connected: map[int64]bool{10: true}}
	repo := gh.Repo{ID: 10, Admin: true}
	if !CanManageService(u, repo) {
		t.Fatal("expected admin")
	}
	for _, tc := range []struct {
		user *auth.ContextUser
		repo gh.Repo
	}{
		{nil, repo}, {&auth.ContextUser{Role: "viewer", Connected: u.Connected}, repo},
		{&auth.ContextUser{Role: "admin"}, repo}, {u, gh.Repo{ID: 11, Admin: true}},
		{u, gh.Repo{ID: 10, Admin: true, Archived: true}}, {u, gh.Repo{ID: 10, Push: true}},
	} {
		_, err := (Store{OAuth: true}).SaveService(t.Context(), tc.user, tc.repo, "register", 0, 0, exampleService(), nil)
		if !errors.Is(err, auth.ErrDenied) {
			t.Errorf("allowed unauthorized change, err=%v", err)
		}
	}
	for _, input := range []string{"service_id=0", "service_id=x", "service_id=-1", "service_id=1&service_id=2"} {
		q, _ := url.ParseQuery(input)
		if _, err := ParseFilter(q); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	if f, err := ParseFilter(url.Values{"service_id": {"45"}}); err != nil || f.ServiceID != 45 {
		t.Fatal("bad service filter")
	}
}

func deploymentClient(t *testing.T, env, state string, status int) *github.Client {
	t.Helper()
	return github.NewClient(&http.Client{Transport: fakeGitHub(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" {
			t.Fatal("unexpected mutation")
		}
		code := 200
		var body string
		switch r.URL.Path {
		case "/repos/acme/web/deployments":
			if r.URL.Query().Get("environment") != "web-staging" || r.URL.Query().Get("per_page") != "5" {
				t.Fatal(r.URL)
			}
			body = fmt.Sprintf(`[{"id":20,"sha":"%s","ref":"main","environment":%q,"creator":{"login":"test"},"created_at":"2026-01-01T01:00:00Z","payload":{"private":"must not be stored"}}]`, strings.Repeat("a", 40), env)
		case "/repos/acme/web/deployments/20/statuses":
			if r.URL.Query().Get("per_page") != "1" {
				t.Fatal("unbounded status query")
			}
			code = status
			body = fmt.Sprintf(`[{"id":50,"environment":"web-staging","state":%q,"created_at":"2026-01-01T01:05:00Z"}]`, state)
			if state == "" {
				body = "[]"
			}
			if code != 200 {
				body = `{"message":"forbidden"}`
			}
		default:
			t.Fatal(r.URL)
		}
		return &http.Response{Request: r, StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
}

func TestReadDeploymentReports(t *testing.T) {
	for _, tc := range []struct {
		env, state string
		code       int
		want       string
	}{
		{"web-staging", "success", 200, "success"}, {"web-staging", "inactive", 200, "inactive"},
		{"web-staging", "another", 200, "unknown"}, {"web-staging", "", 200, "unknown"},
		{"api-staging", "success", 200, ""}, {"web-staging", "success", 403, ""},
	} {
		reports, err := readDeployments(t.Context(), deploymentClient(t, tc.env, tc.state, tc.code), "acme", "web", "web-staging")
		if tc.want == "" {
			if err == nil || len(reports) != 0 {
				t.Fatal("accepted missing or mismatched deployment data")
			}
		} else if err != nil || len(reports) != 1 || reports[0].State != tc.want || reports[0].Actor != "test" || reports[0].ID != 20 {
			t.Fatalf("%+v %v", reports, err)
		}
	}
}

func TestDeploymentFailurePreservesHistory(t *testing.T) {
	t.Run("saved", func(t *testing.T) {
		testDeploymentFailure(t, nil)
	})
	t.Run("commit failure", func(t *testing.T) {
		testDeploymentFailure(t, errors.New("commit failed"))
	})
}

func testDeploymentFailure(t *testing.T, commitErr error) {
	t.Helper()
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Store{DB: db, Org: "acme", OAuth: true}
	lease := time.Now().Add(time.Minute)
	db.ExpectQuery("WITH due AS").WithArgs(int64(10)).WillReturnRows(pgxmock.NewRows([]string{"id", "name", "next_sync_at"}).AddRow(int64(7), "web-staging", lease))
	db.ExpectBegin()
	db.ExpectExec("UPDATE service_environments").WithArgs(int64(7), lease, float64(300), pgxmock.AnyArg()).WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	commit := db.ExpectCommit()
	if commitErr != nil {
		commit.WillReturnError(commitErr)
	}
	// pgx.BeginFunc always defers Rollback, including after a successful Commit.
	db.ExpectRollback().WillReturnError(pgx.ErrTxClosed)
	err = s.syncEnvironment(t.Context(), deploymentClient(t, "web-staging", "success", 403), 10, "web")
	if !errors.Is(err, commitErr) {
		t.Fatalf("recording GitHub access error returned %v, want %v", err, commitErr)
	}
	if err = db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
