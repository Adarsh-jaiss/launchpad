package monitor

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v60/github"
	"github.com/pashagolub/pgxmock/v4"
)

const payload = `{
 "installation":{"id":5},
 "repository":{"id":10,"name":"web","owner":{"login":"acme","id":1}},
 "workflow_run":{"id":44,"workflow_id":2,"name":"CI","run_attempt":1,
 "created_at":"2026-12-22T01:00:00Z","updated_at":"2026-12-22T01:01:00Z",
 "status":"completed","conclusion":"failure","actor":{"login":"user"}}
}`

func delivery(s Store, id, body string, valid bool) int {
	secret := []byte("test webhook signing key")
	r := httptest.NewRequest("POST", "/api/v1/webhooks/github", strings.NewReader(body))
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	if !valid {
		mac.Write([]byte("tampered"))
	}
	r.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
	r.Header.Set("X-GitHub-Delivery", id)
	r.Header.Set("X-GitHub-Event", "workflow_run")
	w := httptest.NewRecorder()
	s.Webhook(secret)(w, r)
	return w.Code
}

func TestWebhook(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Store{DB: db, Org: "acme", OrgID: 1, InstallationID: 5}
	for _, tc := range []struct {
		id, body string
		valid    bool
		code     int
	}{
		{"bad-signature", payload, false, 401}, {"malformed", "{", true, 400}, {"missing", "{}", true, 422},
		{"", payload, true, 400}, {"wrong-app", strings.Replace(payload, `"id":5`, `"id":6`, 1), true, 422},
		{"wrong-org", strings.Replace(payload, "acme", "other", 1), true, 422},
		{"too-large", strings.Repeat("a", maxPayload+1), true, 413},
	} {
		if got := delivery(s, tc.id, tc.body, tc.valid); got != tc.code {
			t.Errorf("%q got %d want %d", tc.id, got, tc.code)
		}
	}
	for _, n := range []int64{1, 0, -1} {
		insert := db.ExpectExec("INSERT INTO webhook_events.*ON CONFLICT").WithArgs("run", "workflow_run", []byte(payload))
		want := 202
		if n < 0 {
			insert.WillReturnError(errors.New("offline"))
			want = 503
		} else {
			insert.WillReturnResult(pgxmock.NewResult("INSERT", n))
		}
		if got := delivery(s, "run", payload, true); got != want {
			t.Errorf("rows %d got %d want %d", n, got, want)
		}
	}
	if err := db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFilterAndStatus(t *testing.T) {
	for _, text := range []string{"unknown=x", "status=secret", "status=queued&status=success", "repository_id=-1", "from=2026-09-02&to=2026-09-01", "cursor=1.1.0", "cursor=abc", "cursor=1.1.9999999999"} {
		values, _ := url.ParseQuery(text)
		if _, err := ParseFilter(values); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
	values, _ := url.ParseQuery("status=failure&from=2026-01-01&to=2026-01-01&cursor=500000.22.1")
	f, err := ParseFilter(values)
	if err != nil || f.Until.Sub(*f.From) != 24*time.Hour || f.attempt != 1 || f.runID != 22 {
		t.Fatalf("bad filter %+v %v", f, err)
	}
	if runStatus("future") != "unknown" {
		t.Error("unrecognized state not mapped to unknown")
	}
}

func TestBackoffAndPagination(t *testing.T) {
	delay := time.Hour
	for _, err := range []error{
		&github.AbuseRateLimitError{RetryAfter: &delay},
		&github.RateLimitError{Rate: github.Rate{Reset: github.Timestamp{Time: time.Now().Add(time.Hour)}}},
		&github.ErrorResponse{Response: &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"3600"}}}},
	} {
		if d, limited := retryDelay(err); !limited || d < time.Hour {
			t.Errorf("retry too early %v", d)
		}
	}
	calls := 0
	err := pages(func(opts github.ListOptions) (*github.Response, error) {
		calls++
		return &github.Response{NextPage: 2}, nil
	})
	if calls != 2 || err == nil {
		t.Fatal("non-advancing pagination must stop")
	}
}
