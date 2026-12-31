package review_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/slot"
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
		if _, _, err := job.Transition(p.data, job.Request{Serial: serial, From: from, To: ticket.InProgress, Actor: ticket.Rotor}); err != nil {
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
	rep, _, err := review.LoadReport(p.data, serial)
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

// approvedThenMerged is a project whose correctness reviewer and an "extra" one with checks approved
// round 1, and whose branch only merged the advancing base cleanly since; it is back in review.
func approvedThenMerged(t *testing.T) *rproject {
	t.Helper()
	p := newProject(t, "correctness")
	p.withOrigin(t)
	p.cfg.ReviewerConfigs = append(p.cfg.ReviewerConfigs, config.ReviewerConfig{Name: "extra", Checks: []string{"plan stays pure"}})
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.answer(t, "extra", noFindings)
	p.step(t)
	p.answer(t, review.Judge, approved)
	p.step(t)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	p.advanceBase(t, "y.go", "package y\n")
	p.onBranch(t, func() { testutil.Git(t, p.root, "merge", "-q", "--no-edit", "main") })
	p.back(t, ticket.Merging)
	return p
}

// setReviewer replaces p's [[reviewer]] of rc's name with rc, or adds it.
func (p *rproject) setReviewer(rc config.ReviewerConfig) {
	p.cfg.ReviewerConfigs = slices.DeleteFunc(slices.Clone(p.cfg.ReviewerConfigs), func(r config.ReviewerConfig) bool { return r.Name == rc.Name })
	p.cfg.ReviewerConfigs = append(p.cfg.ReviewerConfigs, rc)
}

func (p *rproject) report(t *testing.T) review.Report {
	t.Helper()
	rep, ok, err := review.LoadReport(p.data, serial)
	if err != nil || !ok {
		t.Fatalf("report: %v, %v", ok, err)
	}
	return rep
}

// An approval only stands under the review config it was given under.
func TestKeepApprovalConfigChanged(t *testing.T) {
	advisory := false
	for name, change := range map[string]func(t *testing.T, p *rproject){
		"reviewer added": func(_ *testing.T, p *rproject) {
			p.setReviewer(config.ReviewerConfig{Name: "docs", Checks: []string{"docs match"}})
		},
		"checks changed": func(_ *testing.T, p *rproject) {
			p.setReviewer(config.ReviewerConfig{Name: "extra", Checks: []string{"plan stays pure", "steps are idempotent"}})
		},
		"capped at advisory": func(_ *testing.T, p *rproject) {
			p.setReviewer(config.ReviewerConfig{Name: "extra", Checks: []string{"plan stays pure"}, Blocking: &advisory})
		},
		"reviewer command": func(_ *testing.T, p *rproject) {
			p.setReviewer(config.ReviewerConfig{Name: "extra", Checks: []string{"plan stays pure"}, Command: []string{"other-agent"}})
		},
		"judge command": func(_ *testing.T, p *rproject) { p.cfg.Review.Judge.Command = []string{"other-judge"} },
	} {
		t.Run(name, func(t *testing.T) {
			p := approvedThenMerged(t)
			change(t, p)
			detail := p.step(t)
			if got := p.status(t); got != ticket.Review {
				t.Fatalf("status = %s", got)
			}
			if !strings.HasPrefix(detail, "approval not kept: review config changed; reviewer correctness ") {
				t.Errorf("detail = %q", detail)
			}
			if got := p.runs(); got["correctness"] != 2 || got["extra"] != 2 {
				t.Errorf("runs = %v, want a full review", got)
			}
			if d := p.step(t); d != "" {
				t.Errorf("next step = %q", d)
			}
		})
	}
}

// With the config unchanged the approval is kept, and the kept report carries its fingerprint.
func TestKeepApprovalCarriesConfig(t *testing.T) {
	p := approvedThenMerged(t)
	config := p.report(t).Config
	if config == "" {
		t.Fatal("the judge's report has no config")
	}
	p.step(t)
	if rep := p.report(t); p.status(t) != ticket.Merging || rep.Kept != p.sha || rep.Config != config {
		t.Errorf("status %s, report = %+v, want it kept with config %s", p.status(t), rep, config)
	}
}

// A report from before fingerprints has none and is kept, whatever the config is now.
func TestKeepApprovalWithoutConfig(t *testing.T) {
	p := approvedThenMerged(t)
	rep := p.report(t)
	rep.Config = ""
	testutil.WriteFile(t, p.data, "state/reports/00002.json", mustJSON(t, rep))
	p.cfg.Review.Judge.Command = []string{"other-judge"}
	p.step(t)
	if rep := p.report(t); p.status(t) != ticket.Merging || rep.Kept != p.sha || rep.Config == "" {
		t.Errorf("status %s, report = %+v, want it kept, now with a config", p.status(t), rep)
	}
}

// The fingerprint is of what each agent was launched under: checks changed while the round ran
// were judged by no one, so the approval isn't kept.
func TestReportConfigIsTheLaunchs(t *testing.T) {
	p := newProject(t, "correctness")
	p.withOrigin(t)
	extra := config.ReviewerConfig{Name: "extra", Checks: []string{"plan stays pure"}}
	p.setReviewer(extra)
	p.step(t)
	extra.Checks = []string{"steps are idempotent"}
	p.setReviewer(extra)
	p.answer(t, "correctness", noFindings)
	p.answer(t, "extra", noFindings)
	p.step(t)
	p.answer(t, review.Judge, approved)
	p.step(t)
	p.back(t, ticket.Merging)
	if detail := p.step(t); !strings.HasPrefix(detail, "approval not kept: review config changed; ") {
		t.Errorf("detail = %q", detail)
	}
}

// While every reviewer waits for a slot the approval is decided again each pass, but logged once.
func TestKeepApprovalConfigChangedWaitingForSlot(t *testing.T) {
	p := approvedThenMerged(t)
	p.cfg.Review.Judge.Command = []string{"other-judge"}
	p.cfg.Slots = config.Slots{Min: 1, Max: 1}
	if err := slot.Claim(p.data, slot.Record{Slot: 1, Worktree: "/elsewhere", Job: "00009"}); err != nil {
		t.Fatal(err)
	}
	if d := p.step(t); !strings.HasPrefix(d, "approval not kept: review config changed; reviewer correctness waits: ") {
		t.Errorf("detail = %q", d)
	}
	if d := p.step(t); d != "" {
		t.Errorf("waiting step = %q, want nothing", d)
	}
}

// A judge that failed twice leaves the fingerprint on its round file too.
func TestFailedJudgeRoundHasConfig(t *testing.T) {
	p := newProject(t, "correctness")
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.step(t)
	for range 2 {
		p.answer(t, review.Judge, "")
		p.step(t)
	}
	b, err := os.ReadFile(review.RoundPath(p.data, serial, review.Judge, 1))
	if err != nil {
		t.Fatal(err)
	}
	var rep review.Report
	if err := json.Unmarshal(b, &rep); err != nil || rep.Problem == "" || rep.Config == "" {
		t.Errorf("round file = %+v, %v", rep, err)
	}
}

// The same focus text gives the same fingerprint whatever file it is read from.
func TestReportConfigIgnoresPaths(t *testing.T) {
	config := func(prompt string) string {
		p := newProject(t, "correctness")
		testutil.WriteFile(t, p.root, prompt, "Look for secrets.\n")
		p.setReviewer(config.ReviewerConfig{Name: "correctness", Prompt: prompt})
		p.reviewed(t, approved)
		return p.report(t).Config
	}
	if a, b := config("a.md"), config("docs/b.md"); a != b || a == "" {
		t.Errorf("configs %q and %q differ by path", a, b)
	}
}
