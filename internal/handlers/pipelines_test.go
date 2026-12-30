package handlers

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
	"github.com/adarsh-jaiss/launchpad/internal/tmpl"
	"github.com/adarsh-jaiss/launchpad/web"
	"github.com/pashagolub/pgxmock/v4"
)

func TestPipelineRendering(t *testing.T) {
	files, err := fs.Sub(web.TemplateFS, "templates")
	if err != nil {
		t.Fatal(err)
	}
	view, err := tmpl.New(files, false)
	if err != nil {
		t.Fatal(err)
	}
	before := renderer
	SetRenderer(view)
	t.Cleanup(func() { SetRenderer(before) })
	page := monitor.Snapshot{Revision: time.UnixMicro(510), Stale: true, Next: "5000.8.2", Runs: []monitor.Run{{ID: 8, Attempt: 2, Repo: "web", Title: "<script>alert(1)</script>", Status: "completed", Conclusion: "failure", Created: time.Now()}}}
	handler := auth.DevPreviewAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.UserFromContext(r.Context()).Repositories = []gh.Repo{{ID: 7, Owner: "acme", Name: "web"}}
		renderPipelines(w, r, page, "acme", false)
	}))
	for _, partial := range []bool{false, true} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/pipelines?repository_id=7&branch=feature%2Ffoo&status=failure", nil)
		if partial {
			r.Header.Set("HX-Target", "pipeline-results")
		}
		handler.ServeHTTP(w, r)
		body := w.Body.String()
		if strings.Contains(body, "<script>alert") || strings.Contains(body, "dev-preview-token") || strings.Contains(body, "ZgotmplZ") {
			t.Error("unsafe pipeline rendering")
		}
		if strings.Contains(body, `data-revision="510"`) == partial {
			t.Error("feed revision missing or repeated in partial")
		}
		if strings.Contains(body, "<form") == partial {
			t.Errorf("unexpected partial mode for %t", partial)
		}
		for _, s := range []string{"Data may be stale", "/web/runs/8/jobs?attempt=2", "cursor=5000.8.2", "&lt;script&gt;", "branch=feature%2Ffoo"} {
			if !strings.Contains(body, s) {
				t.Errorf("missing %q in partial=%t", s, partial)
			}
		}
	}
	w := httptest.NewRecorder()
	view.Partial(w, "job_log", map[string]any{"Log": "<img src=x onerror=alert(1)>", "JobID": int64(42), "Owner": "acme", "Name": "web"})
	if !strings.Contains(w.Body.String(), "&lt;img") || !strings.Contains(w.Body.String(), "log?download=1") {
		t.Error("log rendering is incomplete or unsafe")
	}
}

func TestPipelineScopeBeforeQuery(t *testing.T) {
	handler := auth.DevPreviewAuth(http.HandlerFunc(Pipelines{}.List))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/pipelines?repository_id=9", nil))
	if w.Code != 403 {
		t.Fatalf("inaccessible repository returned %d", w.Code)
	}
}

type streamRecorder struct{ *httptest.ResponseRecorder }

func (streamRecorder) SetWriteDeadline(time.Time) error { return nil }

func TestFeedInitialRefresh(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stop := make(chan struct{})
	close(stop)
	p := Pipelines{Store: monitor.Store{DB: db, OrgID: 1}, Stopping: stop}
	h := auth.DevPreviewAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.UserFromContext(r.Context()).Repositories = []gh.Repo{{ID: 7}}
		p.Events(w, r)
	}))
	for _, test := range []struct {
		since, last string
		refresh     bool
	}{
		{"510", "", false}, {"509", "", true}, {"510", "connected", true}, {"bad", "", true},
	} {
		db.ExpectQuery("SELECT coalesce.*changed_at").WithArgs(int64(1), []int64{7}).WillReturnRows(db.NewRows([]string{"revision"}).AddRow(time.UnixMicro(510)))
		r := httptest.NewRequest("GET", "/api/v1/events?since="+test.since, nil)
		r.Header.Set("Last-Event-ID", test.last)
		w := streamRecorder{httptest.NewRecorder()}
		h.ServeHTTP(w, r)
		text := w.Body.String()
		if !strings.Contains(text, "id: connected") || strings.Contains(text, "event: refresh") != test.refresh {
			t.Fatalf("wrong initial event for %+v: %s", test, text)
		}
	}
	if err := db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
