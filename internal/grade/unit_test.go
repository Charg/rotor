package grade_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// newBugProject is newJobProject with job 00002 a bug, graded as a whole; withTickets
// keeps its three done tickets, else it has none.
func newBugProject(t *testing.T, maxAttempts int, withTickets bool) *fproject {
	t.Helper()
	p := newJobProject(t, maxAttempts)
	spec := p.job(t).Path
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	data := strings.Replace(string(b), "---\n", "---\nkind: bug\n", 1) + "\n## Reproduction\n\nRun it; it crashes.\n"
	if err := os.WriteFile(spec, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if !withTickets {
		if err := os.RemoveAll(filepath.Join(filepath.Dir(spec), "issues")); err != nil {
			t.Fatal(err)
		}
	}
	if f := p.job(t); f.Status != ticket.Grading || f.Playbook().Grading != job.GradeWholeUnit {
		t.Fatalf("bug is %s, grading %v", f.Status, f.Playbook().Grading)
	}
	return p
}

// unitGraders returns the grader terminals the core still has, failing on any but a whole-unit one.
func (p *fproject) unitGraders(t *testing.T) []hc.Terminal {
	t.Helper()
	terms, err := p.core.List(t.Context(), hc.ListParams{All: true, Labels: map[string]string{hc.LabelRole: hc.RoleGrader}})
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range terms {
		if term.Label(hc.LabelGrades) != "00002" {
			t.Fatalf("grader %s judges %q, want the whole bug", term.Address, term.Label(hc.LabelGrades))
		}
	}
	return terms
}

// unitAnswer plays the whole-unit grader: it writes verdict and goes idle.
func (p *fproject) unitAnswer(t *testing.T, verdict string) {
	t.Helper()
	gs := p.unitGraders(t)
	if len(gs) != 1 || !gs[0].Live() {
		t.Fatalf("graders = %+v, want one live", gs)
	}
	testutil.WriteFile(t, p.root, ".rotor/verdicts/00002.json", verdict)
	if err := p.core.SetStatus(gs[0].Address, idle); err != nil {
		t.Fatal(err)
	}
}

func TestUnitGrade(t *testing.T) {
	for _, withTickets := range []bool{false, true} {
		t.Run(fmt.Sprintf("tickets=%v", withTickets), func(t *testing.T) {
			wantTickets := ""
			if withTickets {
				wantTickets = " 01:done 02:done 03:done"
			}
			t.Run("satisfied", func(t *testing.T) {
				p := newBugProject(t, 3, withTickets)
				detail := p.step(t)
				gs := p.unitGraders(t)
				if len(gs) != 1 {
					t.Fatalf("graders = %+v, want one", gs)
				}
				g := gs[0]
				if !strings.Contains(detail, "grader "+g.Address+" for 00002") {
					t.Errorf("detail = %q", detail)
				}
				if g.Label(hc.LabelJob) != "00002" || g.Label(hc.LabelProject) != "proj" || g.Label(app.LabelTab) == "" {
					t.Errorf("labels = %v", g.Labels)
				}
				if !slices.Contains(p.tabs(), "g-00002") {
					t.Errorf("tabs = %q, want g-00002", p.tabs())
				}
				prompt := p.core.Sent(g.Address)
				if len(prompt) != 1 {
					t.Fatalf("grader got %q", prompt)
				}
				for _, want := range []string{
					"bug 00002: Feature two", p.job(t).Path, "Reproduction", "test-only commit", "fails without the fix",
					"git worktree add --detach", "git worktree remove", "root cause", "`just test`", p.commits[1][:7] + " feat: 1",
					grade.VerdictPath(p.root, fid), job.ResultPath(p.root, fserial), "/wt/00002", `rotor concern "<title>"`,
				} {
					if !strings.Contains(prompt[0], want) {
						t.Errorf("prompt lacks %q:\n%s", want, prompt[0])
					}
				}
				run := p.core.CallsTo("terminal.run")
				if rp := run[len(run)-1].(hc.RunParams); rp.Env[grade.EnvVerdict] != grade.VerdictPath(p.root, fid) || rp.Env[grade.EnvGrading] != "00002" {
					t.Errorf("run = %+v", rp)
				}

				// A second step before the verdict, by a fresh Grader as after a restart, starts nothing.
				if d := p.step(t); d != "" {
					t.Fatalf("while working: %q", d)
				}
				if n := p.graderRuns(); n != 1 {
					t.Fatalf("graders started = %d", n)
				}
				p.unitAnswer(t, satisfied)
				p.step(t)
				if got := p.statuses(t); got != "merging"+wantTickets {
					t.Errorf("statuses = %s", got)
				}
				if gs := p.unitGraders(t); len(gs) != 0 {
					t.Errorf("graders left: %+v", gs)
				}
				for _, path := range []string{grade.GraderRecordPath(p.root, fid), grade.RecordPath(p.root, fid)} {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Errorf("record %s left: %v", path, err)
					}
				}
				if got := p.core.Sent(p.worker); len(got) != 0 {
					t.Errorf("worker got %q", got)
				}
			})

			t.Run("needs revision", func(t *testing.T) {
				p := newBugProject(t, 3, withTickets)
				p.step(t)
				p.unitAnswer(t, revise)
				p.step(t)
				if got := p.statuses(t); got != "in-progress"+wantTickets {
					t.Fatalf("statuses = %s, want in-progress with no ticket reopened", got)
				}
				f := p.job(t)
				if f.Attempts != 1 {
					t.Errorf("attempts = %d", f.Attempts)
				}
				sent := p.core.Sent(p.worker)
				if len(sent) != 1 || !strings.Contains(sent[0], "revision attempt 1/3") || !strings.Contains(sent[0], "want 2, got 3") {
					t.Fatalf("worker got %q", sent)
				}
				trailer := "`Rotor-Ticket: 00002`"
				if withTickets {
					trailer = "`Rotor-Ticket: 00002/<NN>`"
				}
				if !strings.Contains(sent[0], trailer) || strings.Contains(sent[0], "rotor ticket done") {
					t.Errorf("feedback = %q, want %s", sent[0], trailer)
				}
				// Further steps send nothing more.
				if _, err := p.grader().Grade(t.Context(), fid); err == nil {
					t.Error("grading an in-progress bug: want an error")
				}
				if got := p.core.Sent(p.worker); len(got) != 1 {
					t.Errorf("worker got %q", got)
				}
			})
		})
	}
}

// A board killed after the feedback went out but before the bug moved: the next step finishes the
// job without sending again.
func TestUnitResumeAfterFeedbackSent(t *testing.T) {
	p := newBugProject(t, 3, false)
	p.step(t)
	p.unitAnswer(t, revise)
	round, err := grade.Round(p.root, fid)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, p.root, ".rotor/graders/00002.json", fmt.Sprintf(`{"round": %d, "terminal": "", "sent": true}`, round))
	p.step(t)
	if got := p.statuses(t); got != "in-progress" {
		t.Errorf("statuses = %s", got)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("worker got %q", got)
	}
}

// Restarted boards mid-round start no second grader, and the verdict is acted on once.
func TestUnitRestartStartsNoSecondGrader(t *testing.T) {
	p := newBugProject(t, 3, true)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00002"}) {
		t.Fatalf("board 1 did %q", got)
	}
	for range 2 {
		if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 {
			t.Fatalf("restart did %q", done(pass))
		}
	}
	if n := p.graderRuns(); n != 1 {
		t.Fatalf("graders started = %d", n)
	}
	p.unitAnswer(t, satisfied)
	p.board().Pass(t.Context())
	if got := p.statuses(t); got != "merging 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if n := p.graderRuns(); n != 1 {
		t.Errorf("graders started = %d", n)
	}
}

func TestUnitFailed(t *testing.T) {
	p := newBugProject(t, 3, false)
	p.step(t)
	p.unitAnswer(t, failedVerdict)
	p.step(t)
	if got := p.statuses(t); got != "failed" {
		t.Errorf("statuses = %s", got)
	}
}

// [grader] prompt replaces only the feature kind's prompt.
func TestUnitIgnoresGraderPromptOverride(t *testing.T) {
	p := newBugProject(t, 3, false)
	testutil.WriteFile(t, p.root, "custom.md", "custom grader {{.ID}}\n")
	p.cfg.Grader.Prompt = "custom.md"
	p.step(t)
	gs := p.unitGraders(t)
	if len(gs) != 1 {
		t.Fatalf("graders = %+v", gs)
	}
	if prompt := p.core.Sent(gs[0].Address); len(prompt) != 1 || strings.Contains(prompt[0], "custom grader") {
		t.Errorf("prompt = %q, want the built-in bug prompt", prompt)
	}
}

// newChoreProject is newJobProject with job 00002 a chore, graded by verify alone.
func newChoreProject(t *testing.T) *fproject {
	t.Helper()
	p := newJobProject(t, 3)
	spec := p.job(t).Path
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec, []byte(strings.Replace(string(b), "---\n", "---\nkind: chore\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if f := p.job(t); f.Status != ticket.Grading || f.Playbook().Grading != job.GradeVerify {
		t.Fatalf("chore is %s, grading %v", f.Status, f.Playbook().Grading)
	}
	return p
}

func TestVerifyGrade(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, want string
	}{
		{"satisfied", `{"verdict":"satisfied","criteria":[{"text":"` + "`just test`" + ` passes","met":true},` +
			`{"text":"changes stay inside touches","met":false,"advisory":true,"evidence":"outside touches: go.mod"}],` +
			`"feedback":"Warning: outside touches: go.mod"}`, "merging 01:done 02:done 03:done"},
		{"needs revision", `{"verdict":"needs_revision","criteria":[{"text":"` + "`just test`" + ` passes","met":false}],` +
			`"feedback":"Verify command ` + "`just test`" + ` failed"}`, "in-progress 01:done 02:done 03:done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newChoreProject(t)
			g := p.grader()
			g.Rotor = "/bin/rotor"
			detail, err := g.Grade(t.Context(), fid)
			if err != nil {
				t.Fatal(err)
			}
			gs := p.unitGraders(t)
			if len(gs) != 1 || !strings.Contains(detail, "grader "+gs[0].Address+" for 00002") {
				t.Fatalf("graders = %+v, detail %q", gs, detail)
			}
			runs := p.core.CallsTo("terminal.run")
			rp := runs[len(runs)-1].(hc.RunParams)
			want := []string{"/bin/rotor", "grade", "verify", "--base", "main", "00002"}
			if !slices.Equal(rp.Argv, want) || rp.Cwd != "/wt/00002" {
				t.Errorf("grader runs %q in %s, want %q in /wt/00002", rp.Argv, rp.Cwd, want)
			}
			if rp.Env[grade.EnvVerdict] != filepath.Join(p.root, ".rotor/verdicts/00002.json") {
				t.Errorf("env = %v", rp.Env)
			}
			if n := len(p.core.CallsTo("terminal.send")); n != 0 {
				t.Errorf("%d sends: the verify grader is no agent and gets no prompt", n)
			}

			// Still running: nothing to collect yet.
			if detail, err := g.Grade(t.Context(), fid); err != nil || detail != "" || p.job(t).Status != ticket.Grading {
				t.Fatalf("step while running: %q, %v, %s", detail, err, p.job(t).Status)
			}
			testutil.WriteFile(t, p.root, ".rotor/verdicts/00002.json", tc.verdict)
			if err := p.core.Finish(gs[0].Address, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := g.Grade(t.Context(), fid); err != nil {
				t.Fatal(err)
			}
			if got := p.statuses(t); got != tc.want {
				t.Errorf("statuses = %q, want %q", got, tc.want)
			}
			if p.graderRuns() != 1 {
				t.Errorf("%d graders started", p.graderRuns())
			}
			if gs := p.unitGraders(t); len(gs) != 0 {
				t.Errorf("grader left: %+v", gs)
			}
		})
	}
}

// A verify command that fails at once ends its terminal before the app shows it in its tab. The
// grader still ran: its verdict is applied, not rolled back and retried, and its tab is closed.
func TestVerifyGraderExitsBeforeShown(t *testing.T) {
	p := newChoreProject(t)
	tabs := p.tabs()
	verdict := `{"verdict":"needs_revision","criteria":[{"text":"` + "`just test`" + ` passes","met":false}],` +
		`"feedback":"Verify command ` + "`just test`" + ` failed"}`
	// The verify grader writes its verdict and exits; the app never lays it out.
	p.core.After("terminal.run", func(c hctest.Call) {
		rp := c.Params.(hc.RunParams)
		if rp.Labels[hc.LabelRole] != hc.RoleGrader {
			return
		}
		terms, err := p.core.List(context.Background(), hc.ListParams{Labels: rp.Labels})
		if err != nil || len(terms) == 0 {
			panic(fmt.Sprint("grader not found: ", err))
		}
		if err := os.WriteFile(rp.Env[grade.EnvVerdict], []byte(verdict), 0o644); err != nil {
			panic(err)
		}
		if err := p.core.Finish(terms[len(terms)-1].Address, 1); err != nil {
			panic(err)
		}
	})
	g := p.grader()
	g.Rotor = "/bin/rotor"
	if _, err := g.Grade(t.Context(), fid); err != nil {
		t.Fatalf("start verify grader: %v", err)
	}
	if _, err := g.Grade(t.Context(), fid); err != nil {
		t.Fatalf("collect verdict: %v", err)
	}
	if got, want := p.statuses(t), "in-progress 01:done 02:done 03:done"; got != want {
		t.Errorf("statuses = %q, want %q", got, want)
	}
	if f := p.job(t); f.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", f.Attempts)
	}
	if sent := p.core.Sent(p.worker); len(sent) != 1 || !strings.Contains(sent[0], "Verify command") {
		t.Errorf("worker got %q, want the feedback", sent)
	}
	if p.graderRuns() != 1 {
		t.Errorf("%d graders started, want 1", p.graderRuns())
	}
	if gs := p.unitGraders(t); len(gs) != 0 {
		t.Errorf("grader left: %+v", gs)
	}
	if got := p.tabs(); !slices.Equal(got, tabs) {
		t.Errorf("tabs = %q, want %q", got, tabs)
	}
}
