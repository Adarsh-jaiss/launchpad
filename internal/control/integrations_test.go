package control

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/pashagolub/pgxmock/v4"
)

func TestCloudflareAccountLifecycle(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	account := strings.Repeat("c", 32)
	token := "sample-verification-token"
	checks := 0
	s := Service{DB: db, Edge: cf.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		checks++
		if r.Method != "GET" || r.URL.String() != "https://api.cloudflare.com/client/v4/accounts/"+account+"/workers/subdomain" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatal("unexpected verification request")
		}
		if checks == 1 {
			return response(r, 403, "denied")
		}
		return response(r, 200, `{"success":true,"result":{"subdomain":"example"}}`)
	})}}
	u := &auth.ContextUser{ID: 7, Connected: map[int64]bool{}}
	ctx := t.Context()
	if u.CloudflareEnabled() {
		t.Fatal("unexpected initial access")
	}
	if err := s.SetCloudflare(ctx, u, account, token); !errors.Is(err, ErrAccount) {
		t.Fatal(err)
	}
	db.ExpectExec("WITH changed AS .*INSERT INTO audit_logs").WithArgs(u.ID, account, "").WillReturnResult(pgxmock.NewResult("INSERT", 1))
	if err := s.SetCloudflare(ctx, u, account, token); err != nil {
		t.Fatal(err)
	}
	u.CloudflareAccount = account
	if err := s.SetCloudflare(ctx, u, account, token); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	db.ExpectExec("WITH changed AS .*INSERT INTO audit_logs").WithArgs(u.ID, "", account).WillReturnResult(pgxmock.NewResult("INSERT", 1))
	if err := s.SetCloudflare(ctx, u, "", ""); err != nil || checks != 2 {
		t.Fatal(err, checks)
	}
	if err := db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCloudflareDefaultBlocksControlAndQueuedDispatch(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Service{DB: db}
	_, _, repo := fixture()
	repo.Admin = true
	u := &auth.ContextUser{ID: 7, Role: "admin", Connected: map[int64]bool{repo.ID: true}}
	for _, action := range []string{"deploy", "restore"} {
		cmd := Command{Action: action, PolicyID: policyID}
		if _, err := s.Submit(t.Context(), u, repo, 2, cmd, "abcdefghijklmnop"); !errors.Is(err, ErrDenied) {
			t.Fatal("submitted disabled action", err)
		}
		q := Request{Actor: u.ID, Connection: 10, RepoID: repo.ID, State: "sending", Created: time.Now(), Command: cmd}
		db.ExpectQuery("SELECT u.oauth_token,b.role,coalesce").WithArgs(q.Actor, q.Connection, q.RepoID).WillReturnRows(
			db.NewRows([]string{"token", "role", "account"}).AddRow("unused", "admin", ""))
		if state, detail := s.process(t.Context(), &q); state != "denied" || !strings.Contains(detail, "disabled") {
			t.Fatal(state, detail)
		}
	}
	p := cf.Project{Account: strings.Repeat("a", 32)}
	for _, account := range []string{"", strings.Repeat("b", 32)} {
		u.CloudflareAccount = account
		if err := s.Connect(t.Context(), u, repo, p, "valid-looking-token-example"); !errors.Is(err, ErrDenied) {
			t.Fatal("account mismatch accepted", err)
		}
	}
	if err := db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRollbackScope(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Service{DB: db}
	u := &auth.ContextUser{Connected: map[int64]bool{3: true, 4: true}, Repositories: []gh.Repo{{ID: 3}, {ID: 5}}}
	for _, id := range []int64{4, 5} {
		if _, err := s.Rollbacks(t.Context(), u, id); !errors.Is(err, ErrDenied) {
			t.Fatal("inaccessible repository accepted")
		}
	}
	db.ExpectQuery("SELECT a.repo_id.*p.project->>'account'").WithArgs([]int64{3}, "").WillReturnRows(
		db.NewRows([]string{"repo", "workflow", "run", "attempt", "action", "from", "to", "reason", "state", "detail", "actor", "time"}).
			AddRow(int64(3), int64(2), int64(505), 1, "plan", "21", "20", "fix staging", "succeeded", "", "developer", time.Now()))
	list, err := s.Rollbacks(t.Context(), u, 0)
	if err != nil || len(list) != 1 || list[0].RepoID != 3 || list[0].Action != "plan" || list[0].To != "20" {
		t.Fatal(list, err)
	}
	if err := db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
