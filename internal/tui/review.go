package tui

import (
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// reviewState draws job f's state in review (board.State.Review), "" when it has none.
func (m *Model) reviewState(f *job.Job) string {
	l, _ := m.state().Review(f)
	return m.stateText(f, l)
}

// reviewLines are the expanded pane's code review: each reviewer's status this round (a job in
// review) or in the last report, then the last report's verdict and findings by severity, the
// rejected ones only counted. None when the job has no review.
func (m *Model) reviewLines(f *job.Job) []string {
	r, ok := m.files.Reviews[f.Serial]
	if !ok {
		return nil
	}
	st := m.state()
	var out []string
	head := label("Review")
	if f.Status == ticket.Review {
		out = append(out, head+fmt.Sprintf("round %d", st.ReviewRound(f))+stDim.Render(" · ")+m.reviewState(f))
		for _, name := range append(st.ReviewerNames(f), review.Judge) {
			rec, ok := st.RoundRecord(f, name)
			switch {
			case !ok && st.SlotWait(f, name) != "":
				out = append(out, "  "+stHeld.Render(glyphHeld+" "+name+" waits: "+st.SlotWait(f, name)))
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
		if r.HasReport && r.Report.Round < st.ReviewRound(f) {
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
