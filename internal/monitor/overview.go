package monitor

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Day reports attempts by creation day in UTC. Non-decisive outcomes stay separate.
type Day struct {
	Date                                      string
	Passed, Failed, Other, Active             int
	SuccessHeight, FailureHeight, OtherHeight int
}

func (d Day) Total() int { return d.Passed + d.Failed + d.Other + d.Active }

// Overview aggregates a complete interval independently of the paginated feed.
type Overview struct {
	Services                            []ServiceRecord
	Days                                []Day
	Total, Passed, Failed, Active, Peak int
	Rate                                string
	Recent                              []Run
}

func NewOverview(now time.Time, days int) Overview {
	start := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, 1-days)
	o := Overview{Days: make([]Day, days), Rate: "—"}
	for i := range o.Days {
		o.Days[i].Date = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	return o
}

func (o *Overview) Summarize() {
	o.Total, o.Passed, o.Failed, o.Active, o.Peak, o.Rate = 0, 0, 0, 0, 1, "—"
	for _, d := range o.Days {
		o.Total += d.Total()
		o.Passed += d.Passed
		o.Failed += d.Failed
		o.Active += d.Active
		o.Peak = max(o.Peak, d.Total())
	}
	if o.Passed+o.Failed > 0 {
		o.Rate = fmt.Sprintf("%.1f%%", 100*float64(o.Passed)/float64(o.Passed+o.Failed))
	}
	for i, d := range o.Days {
		o.Days[i].SuccessHeight = d.Passed * 100 / o.Peak
		o.Days[i].FailureHeight = d.Failed * 100 / o.Peak
		o.Days[i].OtherHeight = (d.Other + d.Active) * 100 / o.Peak
	}
}

func (s Store) Overview(ctx context.Context, ids []int64, days int) (Overview, error) {
	o := NewOverview(time.Now(), days)
	if len(ids) == 0 {
		return o, nil
	}
	from, _ := time.Parse(time.DateOnly, o.Days[0].Date)
	var batch pgx.Batch
	batch.Queue(`SELECT (w.created_at AT TIME ZONE 'UTC')::date - ($3::timestamptz AT TIME ZONE 'UTC')::date,
 count(*) FILTER(WHERE conclusion='success'),
 count(*) FILTER(WHERE conclusion IN ('failure','timed_out','startup_failure')),
 count(*) FILTER(WHERE status IN ('pending','queued','in_progress','waiting','requested')),count(*)
 FROM workflow_runs w JOIN repositories r ON r.id=w.repository_id
 WHERE r.organization_id=$1 AND r.installed AND r.id=ANY($2::bigint[]) AND w.created_at >= $3 AND w.created_at < $4
 GROUP BY 1`, s.OrgID, ids, from, from.AddDate(0, 0, days)).Query(func(rows pgx.Rows) error {
		for rows.Next() {
			var i, n int
			var d Day
			if err := rows.Scan(&i, &d.Passed, &d.Failed, &d.Active, &n); err != nil {
				return err
			}
			if i < 0 || i >= days {
				return fmt.Errorf("invalid overview day")
			}
			d.Date = o.Days[i].Date
			d.Other = n - d.Passed - d.Failed - d.Active
			o.Days[i] = d
		}
		return rows.Err()
	})
	s.queueRuns(&batch, ids, Filter{From: &from}, 6, &o.Recent)
	if s.OAuth {
		s.queueServices(&batch, ids, &o.Services)
	}
	if err := s.DB.SendBatch(ctx, &batch).Close(); err != nil {
		return Overview{}, err
	}
	o.Summarize()
	return o, nil
}
