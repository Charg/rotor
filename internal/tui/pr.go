package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

// PR status on the board: the merge watcher's snapshot of each job's PR (merge.PRSnapshot),
// rendered as its one derived status (merge.Status), coloured by tone. The board never asks
// GitHub itself.

// toneStyles colour a PR status by tone (applyTheme): good as an idle agent, working as a working
// one, waiting on a person as held work, bad as an error.
var toneStyles map[merge.Tone]lipgloss.Style

// prSnapshot is f's PR snapshot, if the watcher wrote one.
func (m *Model) prSnapshot(f *job.Job) (merge.PRSnapshot, bool) {
	s, ok := m.files.PRs[f.Serial]
	return s, ok
}

// prURL is f's PR: the one recorded on it, else its snapshot's (see action.PRURL).
func (m *Model) prURL(f *job.Job) string {
	s, ok := m.prSnapshot(f)
	return action.PRURL(f, s, ok)
}

// stale reports whether s describes an open PR the watcher has stopped reading.
func (m *Model) stale(s merge.PRSnapshot) bool {
	return s.State == merge.StateOpen && s.Bounced == "" && s.Stale(m.now)
}

// prName is "PR #33", or "PR" when the URL has no number.
func prName(s merge.PRSnapshot) string {
	if n := s.Number(); n != "" {
		return "PR #" + n
	}
	return "PR"
}

// prLine is the card's PR line: "PR #33 · tests failed: test" on a merging card, "PR bounced: has
// conflicts" on an in-progress card its PR sent back, else "". A stale one is dim and says so.
func (m *Model) prLine(f *job.Job) string {
	s, ok := m.prSnapshot(f)
	if !ok {
		return ""
	}
	switch {
	case f.Status == ticket.InProgress && s.Bounced != "":
		return stErrText.Render("PR bounced: " + s.Bounced)
	case f.Status == ticket.Merging && s.Bounced == "" && (f.PR == "" || f.PR == s.URL):
		st := merge.Status(s)
		text := prName(s) + " · " + st.Text()
		if m.stale(s) {
			return stDim.Render(text + " (stale)")
		}
		return toneStyles[st.Tone].Render(text)
	}
	return ""
}

// prInfo is the detail pane's and job view's pr section: the URL, the status and detail, the
// checks, the review decision, base and head, and how fresh it is.
func (m *Model) prInfo(f *job.Job) []string {
	s, ok := m.prSnapshot(f)
	if !ok {
		return nil
	}
	sep := stDim.Render(" · ")
	st := merge.Status(s)
	status := toneStyles[st.Tone].Render(st.Text())
	if s.Bounced != "" {
		status = stErrText.Render("bounced: " + s.Bounced)
	}
	out := []string{stBold.Render("pr") + " " + s.URL, "  " + status}
	c := s.Checks
	failed := fmt.Sprintf("%d failed", c.Failed)
	if len(c.FailedNames) > 0 {
		failed += " (" + strings.Join(c.FailedNames, ", ") + ")"
	}
	if c.Failed > 0 {
		failed = stErrText.Render(failed)
	}
	out = append(out, "  checks "+fmt.Sprintf("%d passed", c.Passed)+sep+failed+sep+fmt.Sprintf("%d pending", c.Pending))
	out = append(out, "  review "+decisionText(s.ReviewDecision))
	var refs []string
	if s.Base != "" {
		refs = append(refs, "base "+s.Base)
	}
	if s.Head != "" {
		refs = append(refs, "head "+shortSHA(s.Head))
	}
	if s.AutoMerge {
		refs = append(refs, "auto-merge on")
	}
	if len(refs) > 0 {
		out = append(out, "  "+strings.Join(refs, sep))
	}
	when := "checked " + age(m.now.Sub(s.CheckedAt)) + " ago"
	if !s.ChangedAt.IsZero() {
		when += sep + "unchanged for " + age(m.now.Sub(s.ChangedAt))
	}
	if m.stale(s) {
		when += " (stale)"
	}
	return append(out, "  "+stDim.Render(when))
}

// decisionText renders a review decision: "review required", "approved", or "none".
func decisionText(d string) string {
	if d == "" {
		return "none"
	}
	return strings.ToLower(strings.ReplaceAll(d, "_", " "))
}

// shortSHA is a commit's first 7 characters.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// openRefs opens f's tracker refs in the browser with the board's Opener (t), or says it has
// none: action.OpenRefs, as rotor job refs --open.
func (m *Model) openRefs(f *job.Job) tea.Cmd {
	o := m.opts.Opener
	if len(f.TrackerRefs()) == 0 {
		m.fail(fmt.Errorf("open: job %s has no tracker refs", f.ID()))
		return nil
	}
	if o == nil {
		m.fail(fmt.Errorf("open: no browser opener"))
		return nil
	}
	tmpl := m.opts.Config.Tracker.URL
	return m.run("open", func(ctx context.Context) (string, error) {
		return action.OpenRefs(ctx, o, f, tmpl)
	})
}

// openPR opens f's PR in the browser with the board's Opener, or says it has none.
func (m *Model) openPR(f *job.Job) tea.Cmd {
	url, o := m.prURL(f), m.opts.Opener
	if url == "" {
		m.fail(fmt.Errorf("open: job %s has no PR", f.ID()))
		return nil
	}
	if o == nil {
		m.fail(fmt.Errorf("open: no browser opener"))
		return nil
	}
	return m.run("open", func(ctx context.Context) (string, error) {
		return action.OpenPR(ctx, o, f, url)
	})
}
