package board

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/events"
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

// FailedAtReview reports whether failed job f's last move into failed came from review: the
// failures rotor job waive may waive.
func (s *State) FailedAtReview(f *job.Job) bool {
	return f.Status == ticket.Failed && job.FailedFrom(s.Files.Events, f.Serial) == ticket.Review
}

// Waivable reports whether a person may waive f's review: it is in review, or failed at it.
func (s *State) Waivable(f *job.Job) bool {
	return f.Status == ticket.Review || s.FailedAtReview(f)
}

// sentBackNow reports whether in-progress job f is back with its worker because review requested
// changes: its last move into in-progress came from review.
func (s *State) sentBackNow(f *job.Job) bool {
	if f.Status != ticket.InProgress {
		return false
	}
	id := f.ID()
	for _, e := range slices.Backward(s.Files.Events) {
		if e.Ticket == id && e.To == string(ticket.InProgress) && e.From != e.To {
			return e.From == string(ticket.Review)
		}
	}
	return false
}

// ReviewRound is f's review round: the times it has entered review (review.RoundOf).
func (s *State) ReviewRound(f *job.Job) int { return review.RoundOf(s.Files.Events, f.Serial) }

// ReviewerNames are the reviewers of f's round in review: the enabled ones of its repo
// (config.Reviewers), then any other a record names.
func (s *State) ReviewerNames(f *job.Job) []string {
	var names []string
	for _, r := range s.RepoConfig(f).Reviewers() {
		names = append(names, r.Name)
	}
	var extra []string
	for name := range s.Files.Reviews[f.Serial].Records {
		if name != review.Judge && !slices.Contains(names, name) {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	return append(names, extra...)
}

// RoundRecord is agent name's record of f's current round, if it has one.
func (s *State) RoundRecord(f *job.Job, name string) (review.Record, bool) {
	rec, ok := s.Files.Reviews[f.Serial].Records[name]
	if !ok || rec.Round != s.ReviewRound(f) || rec.State == "" {
		return review.Record{}, false
	}
	return rec, true
}

// SlotWait is why agent name of f's current round waits to start (no free slot for its review
// worktree, review.Record.Waiting), "" when it doesn't.
func (s *State) SlotWait(f *job.Job, name string) string {
	rec, ok := s.Files.Reviews[f.Serial].Records[name]
	if !ok || rec.Round != s.ReviewRound(f) || rec.State != "" {
		return ""
	}
	return rec.Waiting
}

// reviewWait is the first wait of f's current round's agents (SlotWait), "" when none waits.
func (s *State) reviewWait(f *job.Job) string {
	for _, name := range append(s.ReviewerNames(f), review.Judge) {
		if w := s.SlotWait(f, name); w != "" {
			return w
		}
	}
	return ""
}

// Review is job f's state in review: "judging" once the judge runs, else "reviewing
// <finished>/<total>", either with the wait of an agent that waits for a slot; or, back in progress
// after a send-back, "changes requested" with the round. ok is false otherwise.
func (s *State) Review(f *job.Job) (Line, bool) {
	switch {
	case f.Status == ticket.Review:
		wait := s.reviewWait(f)
		if _, ok := s.RoundRecord(f, review.Judge); ok || s.SlotWait(f, review.Judge) != "" {
			return Line{Kind: LineJudging, Text: "judging", Tone: ToneWorking, Wait: wait}, true
		}
		names := s.ReviewerNames(f)
		done := 0
		for _, name := range names {
			if rec, ok := s.RoundRecord(f, name); ok && rec.State != review.Running {
				done++
			}
		}
		return Line{Kind: LineReviewing, Text: fmt.Sprintf("reviewing %d/%d", done, len(names)), Tone: ToneWorking, Wait: wait}, true
	case s.sentBackNow(f):
		return Line{Kind: LineSentBack, Text: "changes requested", Tone: ToneWarn, Note: s.sentBackText(f)}, true
	}
	return Line{}, false
}

// sentBackText is "round <n>/<max>": the send-backs review has used of max_review_rounds.
func (s *State) sentBackText(f *job.Job) string {
	text := fmt.Sprintf("round %d", review.SentBack(s.Files.Events, f.Serial))
	if limit := s.RepoConfig(f).MaxReviewRounds; limit > 0 {
		text += fmt.Sprintf("/%d", limit)
	}
	return text
}

// reviewFailure is the callout text of job f failed at review: the round it failed in and why.
func (s *State) reviewFailure(f *job.Job) string {
	text := fmt.Sprintf("failed at review round %d", s.ReviewRound(f))
	if e, ok := lastFailure(s.Files.Events, f.Serial); ok && e.Detail != "" {
		text += ": " + e.Detail
	}
	return text
}

// lastFailure is job serial's last move into failed.
func lastFailure(evs []events.Event, serial int) (events.Event, bool) {
	id := job.FormatSerial(serial)
	for _, e := range slices.Backward(evs) {
		if e.Ticket == id && e.To == string(ticket.Failed) && e.From != e.To {
			return e, true
		}
	}
	return events.Event{}, false
}

// ReviewReport is the review report to open for job f: its last report, while it is in review or
// failed at review.
func (s *State) ReviewReport(f *job.Job) (string, bool) {
	r, ok := s.Files.Reviews[f.Serial]
	if !ok || !r.HasReport || !s.Waivable(f) {
		return "", false
	}
	return r.ReportPath, true
}
