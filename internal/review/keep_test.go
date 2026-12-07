package review_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const branch = "rotor/00002-feat"

// withOrigin gives p a bare origin holding main and the job's branch.
func (p *rproject) withOrigin(t *testing.T) {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, p.root, "init", "-q", "--bare", origin)
	testutil.Git(t, p.root, "remote", "add", "origin", origin)
	testutil.Git(t, p.root, "push", "-q", "origin", "main", branch)
}

// reviewed takes p's round with reviewer correctness to the judge's report.
func (p *rproject) reviewed(t *testing.T, report string) {
	t.Helper()
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.step(t)
	p.answer(t, review.Judge, report)
	p.step(t)
}

// advanceBase commits file on main and pushes it.
func (p *rproject) advanceBase(t *testing.T, file, content string) {
	t.Helper()
	testutil.WriteFile(t, p.root, file, content)
	testutil.Git(t, p.root, "add", file)
	testutil.Git(t, p.root, "commit", "-q", "-m", "chore: "+file)
	testutil.Git(t, p.root, "push", "-q", "origin", "main")
}

// onBranch runs fn with the job's branch checked out in the main checkout.
func (p *rproject) onBranch(t *testing.T, fn func()) {
	t.Helper()
	testutil.Git(t, p.root, "checkout", "-q", branch)
	fn()
	testutil.Git(t, p.root, "checkout", "-q", "main")
}

// back sends a merging job back to in-progress (its PR's checks failed), unless it is there
// already, and resubmits it to review.
func (p *rproject) back(t *testing.T, from ticket.Status) {
	t.Helper()
	if from != ticket.InProgress {
		if _, _, err := job.Transition(p.root, job.Request{Serial: serial, From: from, To: ticket.InProgress, Actor: ticket.Rotor}); err != nil {
			t.Fatal(err)
		}
	}
	p.toReview(t)
}

// An approved branch that only merged the advancing base cleanly since keeps its approval: no
// agent starts and the job moves to merging.
func TestKeepApprovalAfterCleanBaseMerge(t *testing.T) {
	p := newProject(t, "correctness")
	p.withOrigin(t)
	p.reviewed(t, approved)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	p.advanceBase(t, "y.go", "package y\n")
	p.onBranch(t, func() { testutil.Git(t, p.root, "merge", "-q", "--no-edit", "main") })
	head := testutil.Git(t, p.root, "rev-parse", branch)
	p.back(t, ticket.Merging)
	runs := len(p.core.CallsTo("terminal.run"))

	p.step(t)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	if got := len(p.core.CallsTo("terminal.run")); got != runs {
		t.Errorf("%d agents started", got-runs)
	}
	if e := p.lastEvent(t); e.To != string(ticket.Merging) || e.Detail != "approval kept from "+p.sha {
		t.Errorf("last event = %+v", e)
	}
	rep, _, err := review.LoadReport(p.root, serial)
	if err != nil || rep.Kept != p.sha || rep.SHA != head || rep.Round != 2 || rep.Verdict != review.Approved || len(rep.With(review.Advisory)) != 1 {
		t.Errorf("report = %+v, %v", rep, err)
	}
	if got := p.reviewWorktrees(t); len(got) != 0 {
		t.Errorf("review worktrees = %v", got)
	}
}

func TestKeepApprovalFullReview(t *testing.T) {
	for name, tc := range map[string]struct {
		report string
		change func(t *testing.T, p *rproject)
	}{
		"own commit": {approved, func(t *testing.T, p *rproject) {
			p.onBranch(t, func() {
				testutil.Git(t, p.root, "commit", "-q", "--allow-empty", "-m", "fix: more\n\nRotor-Ticket: 00002/01")
			})
		}},
		"hand-resolved conflict": {approved, func(t *testing.T, p *rproject) {
			p.advanceBase(t, "x.go", "package x // base\n")
			p.onBranch(t, func() {
				if _, err := (gitx.Git{}).Run(t.Context(), p.root, "merge", "-q", "--no-edit", "main"); err == nil {
					t.Fatal("merge didn't conflict")
				}
				testutil.WriteFile(t, p.root, "x.go", "package x // both\n")
				testutil.Git(t, p.root, "add", "x.go")
				testutil.Git(t, p.root, "commit", "-q", "-m", "Merge main")
			})
		}},
		"merge of another branch": {approved, func(t *testing.T, p *rproject) {
			testutil.Git(t, p.root, "checkout", "-q", "-b", "side", "main")
			testutil.WriteFile(t, p.root, "z.go", "package z\n")
			testutil.Git(t, p.root, "add", "z.go")
			testutil.Git(t, p.root, "commit", "-q", "-m", "feat: side")
			testutil.Git(t, p.root, "checkout", "-q", "main")
			p.onBranch(t, func() { testutil.Git(t, p.root, "merge", "-q", "--no-edit", "side") })
		}},
		"changes requested": {changes, func(t *testing.T, p *rproject) {
			p.advanceBase(t, "y.go", "package y\n")
			p.onBranch(t, func() { testutil.Git(t, p.root, "merge", "-q", "--no-edit", "main") })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "correctness")
			p.withOrigin(t)
			p.reviewed(t, tc.report)
			from := p.status(t)
			tc.change(t, p)
			p.back(t, from)
			before := p.runs()["correctness"]

			p.step(t)
			if got := p.status(t); got != ticket.Review {
				t.Fatalf("status = %s", got)
			}
			if got := p.runs()["correctness"]; got != before+1 {
				t.Errorf("correctness ran %d times, want a full review", got)
			}
			if e := p.lastEvent(t); strings.Contains(e.Detail, "kept") {
				t.Errorf("last event = %+v", e)
			}
		})
	}
}
