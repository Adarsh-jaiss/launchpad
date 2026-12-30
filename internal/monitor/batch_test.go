package monitor

import (
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

func TestWorkspaceBatches(t *testing.T) {
	db, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Store{OAuth: true, OrgID: -7, Org: "GitHub", DB: db}
	ids := []int64{42}
	now := time.Now()
	runs := func(b *pgxmock.ExpectedBatch, limit int) {
		b.ExpectQuery("SELECT w.github_run_id").WithArgs(s.OrgID, ids, int64(0), "", "", "", "", "", pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), int64(0), 0, limit, s.Org, int64(0)).
			WillReturnRows(db.NewRows([]string{"run_id", "attempt", "repo_id", "owner", "name", "workflow_id", "workflow_name", "number", "title", "branch", "sha", "actor", "triggering_actor", "event", "status", "conclusion", "created", "updated"}).
				AddRow(int64(5), 1, int64(42), "org", "svc", int64(3), "Build", 1, "test", "main", "ref", "dev", "dev", "push", "completed", "success", now, now))
	}
	services := func(b *pgxmock.ExpectedBatch) {
		b.ExpectQuery("SELECT s.id,s.repo_id").WithArgs(s.OrgID, ids, int64(0), 1).WillReturnRows(db.NewRows([]string{"id"}))
	}
	b := db.ExpectBatch()
	b.ExpectQuery("SELECT .*created_at AT TIME ZONE").WithArgs(s.OrgID, ids, pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnRows(db.NewRows([]string{"day", "passed", "failed", "active", "total"}).AddRow(0, 5, 2, 1, 10))
	runs(b, 6)
	services(b)
	summary, err := s.Overview(t.Context(), ids, 14)
	if err != nil || summary.Total != 10 || summary.Passed != 5 || len(summary.Recent) != 1 {
		t.Fatal("overview", err)
	}
	for _, full := range []bool{true, false} {
		b = db.ExpectBatch()
		if full {
			b.ExpectQuery("SELECT coalesce.*changed_at").WithArgs(s.OrgID, ids).WillReturnRows(db.NewRows([]string{"revision"}).AddRow(now))
		}
		b.ExpectQuery("SELECT CASE WHEN count").WithArgs(int64(7), ids, int64(0)).WillReturnRows(db.NewRows([]string{"sync", "error"}).AddRow(&now, ""))
		runs(b, 31)
		if full {
			services(b)
		}
		page, err := s.PipelinePage(t.Context(), ids, Filter{}, 7, full)
		if err != nil || len(page.Runs) != 1 || page.Runs[0].ID != 5 || page.Stale || page.Revision.Equal(now) != full {
			t.Fatal("pipeline", err)
		}
	}
	if _, err := s.Overview(t.Context(), nil, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PipelinePage(t.Context(), nil, Filter{}, 7, true); err != nil {
		t.Fatal(err)
	}
	if err := db.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
