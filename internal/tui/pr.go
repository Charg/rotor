package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
)

// PR status on the board: the merge watcher's snapshot of each job's PR (merge.PRSnapshot),
// as board.State.PR reads it, coloured by tone. The board never asks GitHub itself.

// prInfo is the detail pane's and job view's pr section: the URL, the status and detail, the
// checks, the review decision, base and head, and how fresh it is.
func (m *Model) prInfo(f *job.Job) []string {
	s, ok := m.files.PRs[f.Serial]
	if !ok {
		return nil
	}
	pr, _ := m.state().PR(f)
	sep := stDim.Render(" · ")
	out := []string{stBold.Render("pr") + " " + s.URL, "  " + toneStyles[pr.Tone].Render(pr.Text)}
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
	if pr.Stale {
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
	url, o := m.state().PRURL(f), m.opts.Opener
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
