package grade_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const (
	satisfied = `{"verdict":"satisfied","criteria":[{"text":"it works","met":true,"evidence":"TestIt passes"}]}`
	revise    = `{"verdict":"needs_revision","criteria":[{"text":"it works","met":false,"evidence":"TestIt fails"}],` +
		`"feedback":"TestIt fails:\n  want 2, got 3"}`
)

var idle = &hc.Status{State: hc.StatusIdle}

func moves(t *testing.T, root string) []string {
	t.Helper()
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, fmt.Sprintf("%s>%s %s", e.From, e.To, e.Detail))
	}
	return out
}

func done(p reconcile.Pass) []string {
	var out []string
	for _, o := range p.Done {
		s := string(o.Kind) + " " + o.ID.String()
		if o.Err != nil {
			s += " ERR " + o.Err.Error()
		}
		out = append(out, s)
	}
	return out
}

func TestGradeRejectsTicket(t *testing.T) {
	p := newJobProject(t, 3)
	_, err := p.grader().Grade(t.Context(), ftid(1))
	if err == nil || !strings.Contains(err.Error(), "00002/01 is a ticket: rotor grades jobs") {
		t.Fatalf("err = %v", err)
	}
	if p.graderRuns() != 0 {
		t.Errorf("grader runs = %d", p.graderRuns())
	}
}

func TestJobGraderRun(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	for _, c := range p.core.CallsTo("terminal.run") {
		rp := c.(hc.RunParams)
		if rp.Labels[hc.LabelRole] != hc.RoleGrader {
			continue
		}
		if !slices.Equal(rp.Argv, []string{"grader-agent", "--flag"}) {
			t.Errorf("argv = %q", rp.Argv)
		}
		if _, ok := rp.Env["CLAUDECODE"]; !ok {
			t.Error("session env not blanked")
		}
		if _, ok := rp.Labels["rotor.ticket"]; ok {
			t.Errorf("grader has a ticket label: %v", rp.Labels)
		}
	}
	for n, g := range p.graders(t) {
		if got := g.Label(hc.LabelGrades); got != ftid(n).String() {
			t.Errorf("grader %02d grades %q", n, got)
		}
	}
}

func TestJobPromptOverride(t *testing.T) {
	p := newJobProject(t, 3)
	testutil.WriteFile(t, p.root, "prompts/grader.md", "judge {{.ID}} of {{.Job}} ({{.JobTitle}}), verdict to {{.Verdict}}\n")
	p.cfg.Grader.Prompt = "prompts/grader.md"
	p.step(t)
	for n, g := range p.graders(t) {
		want := fmt.Sprintf("judge 00002/%02d of 00002 (Feature two), verdict to %s", n, grade.VerdictPath(p.root, ftid(n)))
		if got := p.core.Sent(g.Address); len(got) != 1 || got[0] != want {
			t.Errorf("grader %02d got %q, want %q", n, got, want)
		}
	}
}

func TestJobPromptOverrideMissing(t *testing.T) {
	p := newJobProject(t, 3)
	p.cfg.Grader.Prompt = "prompts/missing.md"
	if _, err := p.grader().Grade(t.Context(), fid); err == nil || !strings.Contains(err.Error(), "grader prompt") {
		t.Fatalf("err = %v", err)
	}
	if p.graderRuns() != 0 {
		t.Errorf("grader runs = %d", p.graderRuns())
	}
}

func TestJobStaleIdleWaits(t *testing.T) {
	p := newJobProject(t, 3)
	p.core.After("terminal.send", nil) // the graders never take up their prompts
	p.step(t)
	if d := p.step(t); d != "" || p.graderRuns() != 3 {
		t.Fatalf("stale idle: %q, runs %d", d, p.graderRuns())
	}
	// 01's grader works a turn and goes idle without a verdict: that counts.
	g := p.graders(t)[1]
	if err := p.core.SetStatus(g.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	p.answer(t, 1, "")
	if d := p.step(t); !strings.HasPrefix(d, "00002/01: no verdict written; retrying") {
		t.Errorf("detail = %q", d)
	}
	if want := map[int]int{1: 2, 2: 1, 3: 1}; !maps(p.runs(), want) {
		t.Errorf("runs = %v", p.runs())
	}
}

func TestJobFeedbackToWorkerDoneUnseen(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, revise)
	p.answer(t, 2, satisfied)
	p.answer(t, 3, satisfied)
	if err := p.core.SetStatus(p.worker, &hc.Status{State: hc.StatusDone}); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
	if got := p.statuses(t); got != "in-progress 01:ready 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
}

func TestJobWorkerSentFeedbackSavesNothing(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, revise)
	p.answer(t, 2, satisfied)
	p.answer(t, 3, satisfied)
	p.step(t)
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
	if saved, _ := ticket.PendingFeedback(p.root, fid); saved != "" {
		t.Errorf("saved feedback = %q", saved)
	}
}

func TestJobRestartMidGradeTakesNoDuplicateActions(t *testing.T) {
	p := newJobProject(t, 3)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00002"}) {
		t.Fatalf("board 1 did %q", got)
	}
	// While the graders work, restarted boards do nothing.
	for i := range 2 {
		if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || len(pass.Next) != 0 {
			t.Fatalf("restart %d did %q, next %v", i, done(pass), pass.Next)
		}
	}
	p.answer(t, 1, revise)
	p.answer(t, 2, satisfied)
	p.answer(t, 3, satisfied)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00002"}) {
		t.Fatalf("after verdicts: %q", got)
	}
	if got := p.statuses(t); got != "in-progress 01:ready 02:done 03:done" {
		t.Fatalf("statuses = %s", got)
	}
	// The job is back in progress with a live worker: nothing more to do, however often the
	// board restarts.
	for i := range 2 {
		if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || len(pass.Next) != 0 {
			t.Fatalf("restart %d did %q, next %v", i, done(pass), pass.Next)
		}
	}
	// Resubmitted with 02 and 03 untouched: the verify gate runs first, and restarted boards
	// start neither a second gate nor a grader while it runs.
	p.redo(t, 1)
	p.submit(t)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00002"}) {
		t.Fatalf("round 2: %q", got)
	}
	p.gateRunning(t)
	for i := range 2 {
		if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || len(pass.Next) != 0 {
			t.Fatalf("restart %d during the gate did %q, next %v", i, done(pass), pass.Next)
		}
	}
	p.gate(t, verifyPassed)
	p.board().Pass(t.Context())
	for i := range 2 {
		if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || len(pass.Next) != 0 {
			t.Fatalf("restart %d during 01's grader did %q, next %v", i, done(pass), pass.Next)
		}
	}
	p.answer(t, 1, satisfied)
	p.board().Pass(t.Context())
	if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 {
		t.Fatalf("after review: %q", done(pass))
	}
	if got := p.statuses(t); got != "merging 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if want := map[int]int{0: 1, 1: 2, 2: 1, 3: 1}; !maps(p.runs(), want) || len(p.core.Sent(p.worker)) != 1 {
		t.Errorf("runs %v, worker sends %d", p.runs(), len(p.core.Sent(p.worker)))
	}
	var jobs []string
	for _, m := range moves(t, p.root) {
		if strings.HasPrefix(m, "in-progress>") || strings.HasPrefix(m, "grading>") {
			jobs = append(jobs, m)
		}
	}
	want := []string{
		"in-progress>grading ",
		"grading>in-progress needs revision (2/3 criteria met), attempt 1/3: tickets 01 back to ready",
		"in-progress>grading ",
		"grading>merging satisfied: 3 tickets (02, 03 kept from round 1), 3/3 criteria met",
	}
	if !slices.Equal(jobs, want) {
		t.Errorf("feature moves = %q\nwant %q", jobs, want)
	}
}
