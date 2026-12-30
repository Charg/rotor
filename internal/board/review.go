package board

import (
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// Review is what the board knows of a job's code review (internal/review): its agents' records
// while it is in review, and its last report.
type Review struct {
	// Records are the reviewers' and the judge's records (review.RecordPath) by name, judge
	// under review.Judge; only for a job in review (they are removed when it leaves).
	Records map[string]review.Record
	// Report is the job's last report (review.ReportPath) when HasReport.
	Report    review.Report
	HasReport bool
	// ReportPath is where the report is kept.
	ReportPath string
}

// readReview reads job f's review: its last report, and its records while it is in review. ok is
// false when it has neither.
func readReview(data string, f *job.Job) (Review, bool, error) {
	r := Review{ReportPath: review.ReportPath(data, f.Serial)}
	rep, ok, err := review.LoadReport(data, f.Serial)
	if err != nil {
		return Review{}, false, err
	}
	r.Report, r.HasReport = rep, ok
	if f.Status == ticket.Review {
		prefix := job.FormatSerial(f.Serial) + "-"
		paths, err := filepath.Glob(filepath.Join(data, review.RecordDir, prefix+"*.json"))
		if err != nil {
			return Review{}, false, err
		}
		for _, p := range paths {
			name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), prefix), ".json")
			rec, err := review.LoadRecord(data, f.Serial, name)
			if err != nil {
				return Review{}, false, err
			}
			if r.Records == nil {
				r.Records = map[string]review.Record{}
			}
			r.Records[name] = rec
		}
	}
	return r, r.HasReport || len(r.Records) > 0, nil
}
