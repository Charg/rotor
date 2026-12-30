package tui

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

// failedAtReview reports whether failed job f's last move into failed came from review: the
// failures rotor job waive (W) may waive.
func (m *Model) failedAtReview(f *job.Job) bool {
	return f.Status == ticket.Failed && job.FailedFrom(m.files.Events, f.Serial) == ticket.Review
}

// waivable reports whether a person may waive f's review (W): it is in review, or failed at it.
func (m *Model) waivable(f *job.Job) bool {
	return f.Status == ticket.Review || m.failedAtReview(f)
}

// sentBackNow reports whether in-progress job f is back with its worker because review requested
// changes: its last move into in-progress came from review.
func (m *Model) sentBackNow(f *job.Job) bool {
	if f.Status != ticket.InProgress {
		return false
	}
	id := f.ID()
	for _, e := range slices.Backward(m.files.Events) {
		if e.Ticket == id && e.To == string(ticket.InProgress) && e.From != e.To {
			return e.From == string(ticket.Review)
		}
	}
	return false
}

// reviewRound is f's review round: the times it has entered review (review.RoundOf).
func (m *Model) reviewRound(f *job.Job) int { return review.RoundOf(m.files.Events, f.Serial) }

// reviewerNames are the reviewers of f's round in review: the enabled ones of its repo
// (config.Reviewers),
// then any other a record names.
func (m *Model) reviewerNames(f *job.Job) []string {
	var names []string
	for _, r := range m.repoConfig(f).Reviewers() {
		names = append(names, r.Name)
	}
	var extra []string
	for name := range m.files.Reviews[f.Serial].Records {
		if name != review.Judge && !slices.Contains(names, name) {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	return append(names, extra...)
}

// roundRecord is agent name's record of f's current round, if it has one.
func (m *Model) roundRecord(f *job.Job, name string) (review.Record, bool) {
	rec, ok := m.files.Reviews[f.Serial].Records[name]
	if !ok || rec.Round != m.reviewRound(f) || rec.State == "" {
		return review.Record{}, false
	}
	return rec, true
}

// slotWait is why agent name of f's current round waits to start (no free slot for its review
// worktree, review.Record.Waiting), "" when it doesn't.
func (m *Model) slotWait(f *job.Job, name string) string {
	rec, ok := m.files.Reviews[f.Serial].Records[name]
	if !ok || rec.Round != m.reviewRound(f) || rec.State != "" {
		return ""
	}
	return rec.Waiting
}

// reviewWait is the first wait of f's current round's agents (slotWait), "" when none waits.
func (m *Model) reviewWait(f *job.Job) string {
	for _, name := range append(m.reviewerNames(f), review.Judge) {
		if w := m.slotWait(f, name); w != "" {
			return w
		}
	}
	return ""
}

// reviewState is the card state of job f in review: "judging" once the judge runs, else
// "reviewing <finished>/<total>", either followed by the wait when an agent waits for a slot; or, back in progress after a send-back, "changes requested
// (round <n>/<max>)". It is "" otherwise.
func (m *Model) reviewState(f *job.Job) string {
	switch {
	case f.Status == ticket.Review:
		wait := ""
		if w := m.reviewWait(f); w != "" {
			wait = stDim.Render(" · ") + stHeld.Render(glyphHeld+" "+w)
		}
		if _, ok := m.roundRecord(f, review.Judge); ok || m.slotWait(f, review.Judge) != "" {
			return stInfo.Render(glyphWorking+" judging") + wait
		}
		names := m.reviewerNames(f)
		done := 0
		for _, name := range names {
			if rec, ok := m.roundRecord(f, name); ok && rec.State != review.Running {
				done++
			}
		}
		return stInfo.Render(glyphWorking) + fmt.Sprintf(" reviewing %d/%d", done, len(names)) + wait
	case m.sentBackNow(f):
		return stWarn.Render(glyphInput+" changes requested") + stDim.Render(" ("+m.sentBackText(f)+")")
	}
	return ""
}

// sentBackText is "round <n>/<max>": the send-backs review has used of max_review_rounds.
func (m *Model) sentBackText(f *job.Job) string {
	s := fmt.Sprintf("round %d", review.SentBack(m.files.Events, f.Serial))
	if limit := m.repoConfig(f).MaxReviewRounds; limit > 0 {
		s += fmt.Sprintf("/%d", limit)
	}
	return s
}

// reviewFailure is the callout text of job f failed at review: the round it failed in and why.
func (m *Model) reviewFailure(f *job.Job) string {
	text := fmt.Sprintf("failed at review round %d", m.reviewRound(f))
	if e, ok := lastFailure(m.files.Events, f.Serial); ok && e.Detail != "" {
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

// reviewLines are the expanded pane's code review: each reviewer's status this round (a job in
// review) or in the last report, then the last report's verdict and findings by severity, the
// rejected ones only counted. None when the job has no review.
func (m *Model) reviewLines(f *job.Job) []string {
	r, ok := m.files.Reviews[f.Serial]
	if !ok {
		return nil
	}
	var out []string
	head := label("Review")
	if f.Status == ticket.Review {
		out = append(out, head+fmt.Sprintf("round %d", m.reviewRound(f))+stDim.Render(" · ")+m.reviewState(f))
		for _, name := range append(m.reviewerNames(f), review.Judge) {
			rec, ok := m.roundRecord(f, name)
			switch {
			case !ok && m.slotWait(f, name) != "":
				out = append(out, "  "+stHeld.Render(glyphHeld+" "+name+" waits: "+m.slotWait(f, name)))
			case !ok && name == review.Judge:
				continue
			case !ok:
				out = append(out, "  "+stDim.Render(glyphIdle+" "+name+" waiting"))
			case rec.State == review.Running:
				out = append(out, "  "+stInfo.Render(glyphWorking)+" "+name+stDim.Render(" running"))
			case rec.State == review.GaveUp:
				out = append(out, "  "+stErrText.Render(glyphFailed)+" "+name+stErrText.Render(" failed")+problem(rec.Problem))
			case rec.State == review.Skipped:
				out = append(out, "  "+skippedText(name))
			default:
				out = append(out, "  "+stOK.Render(glyphDone)+" "+name+stDim.Render(" reported"))
			}
		}
		// The report of an earlier round, until this round's judge writes one.
		head = label("Report")
		if r.HasReport && r.Report.Round < m.reviewRound(f) {
			head = label("Last")
		}
	} else if r.HasReport {
		for i, s := range r.Report.Reviewers {
			lead := strings.Repeat(" ", labelW)
			if i == 0 {
				lead = head
			}
			switch s.Status {
			case review.Failed:
				out = append(out, lead+stErrText.Render(glyphFailed)+" "+s.Name+stErrText.Render(" failed")+problem(s.Problem))
			case review.Skipped:
				out = append(out, lead+skippedText(s.Name))
			default:
				out = append(out, lead+stOK.Render(glyphDone)+" "+s.Name+stDim.Render(" reported"))
			}
		}
		head = label("Report")
	}
	if !r.HasReport {
		return out
	}
	rep := r.Report
	verdict := strings.ReplaceAll(rep.Verdict, "_", " ")
	if verdict == "" {
		verdict = "no verdict"
	}
	line := head + verdict
	if rep.Round > 0 {
		line += stDim.Render(fmt.Sprintf(" · round %d", rep.Round))
	}
	line += stDim.Render(" · " + review.Summary(rep))
	out = append(out, line, "  "+stDim.Render(m.rel(r.ReportPath)))
	if rep.Waived != nil {
		out = append(out, "  "+stWarn.Render("waived")+stDim.Render(": ")+firstLine(rep.Waived.Reason))
	}
	for _, sev := range []struct{ name, title string }{
		{review.Blocking, "Blocking"}, {review.Advisory, "Advisory"}, {review.PreExisting, "Pre-existing"},
	} {
		fs := rep.With(sev.name)
		if len(fs) == 0 {
			continue
		}
		out = append(out, "  "+stBold.Render(sev.title))
		for _, fd := range fs {
			out = append(out, "    "+findingText(fd))
		}
	}
	if n := len(rep.With(review.Rejected)); n > 0 {
		out = append(out, "  "+stDim.Render(fmt.Sprintf("%d rejected", n)))
	}
	return out
}

// skippedText is a reviewer that didn't apply to its round's diff (review.Skipped), muted.
func skippedText(name string) string {
	return stDim.Render(glyphIdle + " " + name + " skipped: no change matches when")
}

// findingText is one finding on a line: its id, reviewer, title and file:line.
func findingText(f review.Finding) string {
	s := stDim.Render(f.ID+" ") + f.Title
	var where []string
	if f.Reviewer != "" {
		where = append(where, f.Reviewer)
	}
	if w := f.Where(); w != "" {
		where = append(where, w)
	}
	if len(where) > 0 {
		s += stDim.Render(" (" + strings.Join(where, ", ") + ")")
	}
	return s
}

func problem(p string) string {
	if p == "" {
		return ""
	}
	return stDim.Render(": " + firstLine(p))
}

// reviewReport is the review report e opens for job f: its last report, while it is in review or
// failed at review.
func (m *Model) reviewReport(f *job.Job) (string, bool) {
	r, ok := m.files.Reviews[f.Serial]
	if !ok || !r.HasReport || !m.waivable(f) {
		return "", false
	}
	return r.ReportPath, true
}
