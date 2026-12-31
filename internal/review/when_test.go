package review_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// docsReviewer runs only when the job changes docs/. The project's job changes only x.go.
var docsReviewer = config.ReviewerConfig{Name: "docs", Checks: []string{"docs match"}, When: []string{"docs/**"}}

func newWhenProject(t *testing.T) *rproject {
	t.Helper()
	p := newProject(t, "correctness")
	p.withOrigin(t)
	p.setReviewer(docsReviewer)
	return p
}

func statuses(rep review.Report) string {
	var out []string
	for _, s := range rep.Reviewers {
		out = append(out, s.Name+":"+s.Status)
	}
	return strings.Join(out, " ")
}

// A reviewer whose when matches no changed file is recorded as skipped, once, with no agent or
// worktree; the judge runs without it and the report lists it.
func TestStageSkipsReviewer(t *testing.T) {
	p := newWhenProject(t)
	detail := p.step(t)
	if !strings.Contains(detail, "reviewer docs skipped: no change matches when") {
		t.Errorf("detail = %q", detail)
	}
	if got := p.names(t); !slices.Equal(got, []string{"correctness"}) {
		t.Fatalf("agents = %v", got)
	}
	if wts := p.reviewWorktrees(t); len(wts) != 1 || !strings.HasSuffix(wts[0], "-review-correctness") {
		t.Errorf("review worktrees = %v", wts)
	}
	rec, err := review.LoadRecord(p.data, serial, "docs")
	if want := (review.Record{Round: 1, SHA: p.sha, State: review.Skipped}); err != nil || rec != want {
		t.Errorf("record = %+v, %v; want %+v", rec, err, want)
	}
	if d := p.step(t); d != "" {
		t.Errorf("busy step = %q", d)
	}
	p.answer(t, "correctness", noFindings)
	p.step(t)
	judge, ok := p.agents(t)[review.Judge]
	if !ok {
		t.Fatal("the judge didn't start")
	}
	if sent := p.core.Sent(judge.Address); len(sent) != 1 || strings.Contains(sent[0], "00002-docs") || !strings.Contains(sent[0], "- correctness: ") {
		t.Errorf("judge's prompt = %q", sent)
	}
	p.answer(t, review.Judge, approved)
	p.step(t)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	if got := statuses(p.report(t)); got != "correctness:reported docs:skipped" {
		t.Errorf("reviewers = %s", got)
	}
	if got := p.runs()["docs"]; got != 0 {
		t.Errorf("docs ran %d times", got)
	}
}

// A when that matches a changed file runs the reviewer.
func TestStageWhenApplies(t *testing.T) {
	p := newWhenProject(t)
	p.setReviewer(config.ReviewerConfig{Name: "docs", Checks: []string{"docs match"}, When: []string{"*.go"}})
	p.step(t)
	if got := p.names(t); !slices.Equal(got, []string{"correctness", "docs"}) {
		t.Errorf("agents = %v", got)
	}
}

// A diff git can't give skips no one: with the base gone the only reviewer's start is tried (and
// fails for want of the merge-base), rather than the round approved with nobody reviewing.
func TestStageUnknownDiffSkipsNoReviewer(t *testing.T) {
	p := newWhenProject(t)
	off := false
	p.setReviewer(config.ReviewerConfig{Name: "correctness", Enabled: &off})
	d := p.dispatcher()
	d.Base = "gone"
	if _, err := (&review.Stage{D: d}).Review(t.Context(), jid); err == nil || !strings.Contains(err.Error(), "find the merge-base with gone") {
		t.Errorf("err = %v, want docs' start to fail", err)
	}
	if rec, err := review.LoadRecord(p.data, serial, "docs"); err != nil || rec.State != "" || p.status(t) != ticket.Review {
		t.Errorf("record = %+v, %v; status %s", rec, err, p.status(t))
	}
}

// With every reviewer skipped no judge runs: rotor approves the round itself. The next round keeps
// that approval while still none applies.
func TestStageEveryReviewerSkipped(t *testing.T) {
	p := newWhenProject(t)
	p.setReviewer(config.ReviewerConfig{Name: "correctness", When: []string{"internal/**"}})
	p.step(t)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	if got := p.runs(); len(got) != 0 {
		t.Errorf("runs = %v", got)
	}
	rep := p.report(t)
	if rep.Verdict != review.Approved || rep.SHA != p.sha || rep.Round != 1 || rep.Findings == nil || len(rep.Findings) != 0 || rep.Config == "" {
		t.Errorf("report = %+v", rep)
	}
	if got := statuses(rep); got != "correctness:skipped docs:skipped" {
		t.Errorf("reviewers = %s", got)
	}
	if _, err := os.Stat(review.RoundPath(p.data, serial, review.Judge, 1)); err != nil {
		t.Error(err)
	}
	if !p.logged(t, ticket.Merging, "review: no reviewer applies") {
		t.Error("the move to merging doesn't say no reviewer applies")
	}

	p.back(t, ticket.Merging)
	p.step(t)
	if rep := p.report(t); p.status(t) != ticket.Merging || rep.Kept != p.sha {
		t.Errorf("status %s, report = %+v, want it kept", p.status(t), rep)
	}
}

// An approval made with the docs reviewer skipped is kept over a clean base merge only while the
// new head's diff still doesn't bring docs in.
func TestKeepApprovalReviewersApply(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, p *rproject)
		runs   int // docs' runs in round 2; -1 for an approval kept
	}{
		"nothing changed":       {func(*testing.T, *rproject) {}, -1},
		"base merge outside it": {func(t *testing.T, p *rproject) { p.mergeBase(t, "y.go") }, -1},
		// main isn't pushed, so the diff against origin's copy reports what the merge brought in.
		"base merge brings docs in": {func(t *testing.T, p *rproject) { p.mergeBase(t, "docs/a.md") }, 1},
		"when now matches": {func(_ *testing.T, p *rproject) {
			p.setReviewer(config.ReviewerConfig{Name: "docs", Checks: []string{"docs match"}, When: []string{"docs/**", "x.go"}})
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			p := newWhenProject(t)
			p.reviewed(t, approved)
			if got := p.status(t); got != ticket.Merging {
				t.Fatalf("status = %s", got)
			}
			tc.change(t, p)
			p.back(t, ticket.Merging)
			detail := p.step(t)
			if tc.runs < 0 {
				if rep := p.report(t); p.status(t) != ticket.Merging || rep.Kept != p.sha {
					t.Errorf("status %s, report = %+v, want it kept", p.status(t), rep)
				}
				return
			}
			if p.status(t) != ticket.Review || !strings.HasPrefix(detail, "approval not kept: review config changed; ") {
				t.Errorf("status %s, detail = %q, want a full review", p.status(t), detail)
			}
			if got := p.runs()["docs"]; got != tc.runs {
				t.Errorf("docs ran %d times, want %d", got, tc.runs)
			}
		})
	}
}

// An approval isn't kept once a reviewer it covered no longer applies, even when none does.
func TestKeepApprovalReviewerDropped(t *testing.T) {
	p := newWhenProject(t)
	p.reviewed(t, approved)
	p.setReviewer(config.ReviewerConfig{Name: "correctness", When: []string{"internal/**"}})
	p.back(t, ticket.Merging)
	p.step(t)
	if rep := p.report(t); p.status(t) != ticket.Merging || rep.Kept != "" || rep.Round != 2 || statuses(rep) != "correctness:skipped docs:skipped" {
		t.Errorf("status %s, report = %+v, want a new one", p.status(t), rep)
	}
}

// A skip is decided once per round: a when changed while the round runs starts nothing.
func TestStageSkipDecidedOncePerRound(t *testing.T) {
	p := newWhenProject(t)
	p.step(t)
	p.setReviewer(config.ReviewerConfig{Name: "docs", Checks: []string{"docs match"}, When: []string{"x.go"}})
	if d := p.step(t); d != "" || p.runs()["docs"] != 0 {
		t.Errorf("step = %q, runs %v", d, p.runs())
	}
}

// logged reports whether the event log has a move to status to with detail.
func (p *rproject) logged(t *testing.T, to ticket.Status, detail string) bool {
	t.Helper()
	evs, err := events.Read(p.data)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(evs, func(e events.Event) bool { return e.To == string(to) && e.Detail == detail })
}

// mergeBase commits file on the local main, unpushed, and merges it into the job's branch.
func (p *rproject) mergeBase(t *testing.T, file string) {
	t.Helper()
	testutil.WriteFile(t, p.root, file, "base\n")
	testutil.Git(t, p.root, "add", file)
	testutil.Git(t, p.root, "commit", "-q", "-m", "chore: "+file)
	p.onBranch(t, func() { testutil.Git(t, p.root, "merge", "-q", "--no-edit", "main") })
}
