package grade_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

var tid = ticket.ID{Feature: 1, Number: 9}

const (
	satisfied = `{"verdict":"satisfied","criteria":[{"text":"it works","met":true,"evidence":"TestIt passes"}]}`
	revise    = `{"verdict":"needs_revision","criteria":[{"text":"it works","met":false,"evidence":"TestIt fails"}],` +
		`"feedback":"TestIt fails:\n  want 2, got 3"}`
)

var idle = &hc.Status{State: hc.StatusIdle}

// project is a repository with one ticket being worked on, a fake core and app wired like herdr,
// and graders that boot idle and start working when prompted. Tests play the grader's part with
// answer.
type project struct {
	root   string
	cfg    config.Config
	core   *hctest.Fake
	app    *apptest.Fake
	worker string
}

func newProject(t *testing.T, maxAttempts int) *project {
	t.Helper()
	root := testutil.GitRepo(t)
	cfg := config.Default(root)
	cfg.Project, cfg.MaxAttempts = "proj", maxAttempts
	cfg.Grader.Command = []string{"grader-agent", "--flag"}
	cfg.Verify = []string{"just test"}
	p := &project{root: root, cfg: cfg, core: hctest.New(), app: apptest.New()}

	created, err := p.app.NewSpace(t.Context(), app.NewSpace{Name: "proj", Tab: "mgmt"})
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, ".rotor/app.json", `{"space_id": "`+created.Space+`"}`)
	p.app.NewTerminal = func(folder string, _ []string) string {
		term, err := p.core.Run(context.Background(), hc.RunParams{Cwd: folder})
		if err != nil {
			panic(err)
		}
		return term.Address
	}
	p.core.After("terminal.run", func(c hctest.Call) {
		rp := c.Params.(hc.RunParams)
		if rp.Labels[hc.LabelRole] != hc.RoleGrader {
			return
		}
		terms, err := p.core.List(context.Background(), hc.ListParams{Labels: rp.Labels})
		if err != nil || len(terms) == 0 {
			panic(fmt.Sprint("grader not found: ", err))
		}
		term := terms[len(terms)-1]
		if tab := term.Label(app.LabelTab); tab != "" {
			if err := p.app.AddTerminal(tab, term.Address); err != nil {
				panic(err)
			}
		}
		if err := p.core.SetStatus(term.Address, idle); err != nil {
			panic(err)
		}
	})
	p.core.After("terminal.send", func(c hctest.Call) {
		sp := c.Params.(hc.SendParams)
		if sp.Terminal == p.worker {
			return
		}
		if err := p.core.SetStatus(sp.Terminal, &hc.Status{State: hc.StatusWorking}); err != nil {
			panic(err)
		}
	})

	w, err := p.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelTicket: tid.String(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	p.worker = w.Address
	if err := p.core.SetStatus(w.Address, idle); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, ".scratch/feat-00001/spec.md", "# spec\n")
	testutil.WriteFile(t, root, ".scratch/feat-00001/issues/09-grading.md", fmt.Sprintf(
		"---\ntitle: Grading\nstatus: in-progress\nattempts: 0\nworker: %s\nbranch: rotor/00001-09-grading\n"+
			"worktree: /wt/00001-09\n---\n\n# 09\n\n## Acceptance criteria\n- [ ] it works\n", w.Address))
	p.submit(t)
	return p
}

func (p *project) grader() *grade.Grader {
	return &grade.Grader{D: &dispatch.Dispatcher{
		Config: p.cfg, Core: p.core, App: p.app, Git: gitx.Git{},
		Poll: time.Millisecond, BootTimeout: 2 * time.Second, ShowTimeout: 200 * time.Millisecond,
	}}
}

// submit is the worker running `rotor ticket submit`.
func (p *project) submit(t *testing.T) {
	t.Helper()
	if _, _, err := ticket.Transition(p.root, ticket.Request{
		ID: tid, From: ticket.InProgress, To: ticket.Grading, Actor: ticket.Worker,
	}); err != nil {
		t.Fatal(err)
	}
}

func (p *project) ticket(t *testing.T) *ticket.Ticket {
	t.Helper()
	tk, err := ticket.Find(p.root, tid)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// graders returns the grader terminals the core still has.
func (p *project) graders(t *testing.T) []hc.Terminal {
	t.Helper()
	terms, err := p.core.List(t.Context(), hc.ListParams{All: true, Labels: map[string]string{hc.LabelRole: hc.RoleGrader}})
	if err != nil {
		t.Fatal(err)
	}
	return terms
}

// graderRuns counts graders started.
func (p *project) graderRuns() int {
	n := 0
	for _, c := range p.core.CallsTo("terminal.run") {
		if c.(hc.RunParams).Labels[hc.LabelRole] == hc.RoleGrader {
			n++
		}
	}
	return n
}

// answer plays the running grader: it writes verdict ("" writes nothing) and goes idle.
func (p *project) answer(t *testing.T, verdict string) {
	t.Helper()
	gs := p.graders(t)
	if len(gs) != 1 || !gs[0].Live() {
		t.Fatalf("graders = %+v, want one live", gs)
	}
	if verdict != "" {
		testutil.WriteFile(t, p.root, ".rotor/verdicts/00001-09.json", verdict)
	}
	if err := p.core.SetStatus(gs[0].Address, idle); err != nil {
		t.Fatal(err)
	}
}

func (p *project) step(t *testing.T) string {
	t.Helper()
	detail, err := p.grader().Grade(t.Context(), tid)
	if err != nil {
		t.Fatalf("grade: %v", err)
	}
	return detail
}

func (p *project) tabs() []string {
	var out []string
	for _, s := range p.app.Layout().Spaces {
		for _, tb := range s.Tabs {
			out = append(out, tb.Name)
		}
	}
	return out
}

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

func TestSatisfied(t *testing.T) {
	p := newProject(t, 3)
	testutil.WriteFile(t, p.root, ".rotor/verdicts/00001-09.json", revise) // stale, from nowhere

	detail := p.step(t)
	gs := p.graders(t)
	if len(gs) != 1 || detail != "grader "+gs[0].Address {
		t.Fatalf("detail %q, graders %+v", detail, gs)
	}
	g := gs[0]
	if g.Label(hc.LabelProject) != "proj" || g.Label(hc.LabelTicket) != "00001/09" || g.Label(app.LabelTab) == "" {
		t.Errorf("grader labels = %v", g.Labels)
	}
	run := p.core.CallsTo("terminal.run")
	rp := run[len(run)-1].(hc.RunParams)
	if !slices.Equal(rp.Argv, []string{"grader-agent", "--flag"}) || rp.Cwd != "/wt/00001-09" ||
		rp.Env[grade.EnvVerdict] != grade.VerdictPath(p.root, tid) || rp.Env[grade.EnvGrading] != tid.String() {
		t.Errorf("run = %+v", rp)
	}
	if _, ok := rp.Env["CLAUDECODE"]; !ok {
		t.Error("session env not blanked")
	}
	if !slices.Contains(p.tabs(), "g-09") {
		t.Errorf("tabs = %q, want g-09", p.tabs())
	}
	if _, err := os.Stat(grade.VerdictPath(p.root, tid)); !os.IsNotExist(err) {
		t.Errorf("stale verdict not removed: %v", err)
	}
	prompt := p.core.Sent(g.Address)
	if len(prompt) != 1 {
		t.Fatalf("grader got %q", prompt)
	}
	for _, want := range []string{
		"ticket 00001/09: Grading", p.ticket(t).Path, "git diff main...HEAD", "`just test`",
		grade.VerdictPath(p.root, tid), "rotor/00001-09-grading", `rotor concern "<title>"`,
	} {
		if !strings.Contains(prompt[0], want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt[0])
		}
	}

	// Still working: nothing to do.
	if d := p.step(t); d != "" || p.graderRuns() != 1 {
		t.Fatalf("while working: %q, runs %d", d, p.graderRuns())
	}

	p.answer(t, satisfied)
	if d := p.step(t); d != "" {
		t.Errorf("detail = %q", d)
	}
	if tk := p.ticket(t); tk.Status != ticket.Review || tk.Attempts != 0 {
		t.Errorf("ticket %s attempts %d", tk.Status, tk.Attempts)
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("grader left: %+v", gs)
	}
	if slices.Contains(p.tabs(), "g-09") {
		t.Errorf("grader tab left: %q", p.tabs())
	}
	if _, err := os.Stat(grade.RecordPath(p.root, tid)); !os.IsNotExist(err) {
		t.Errorf("record left: %v", err)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("worker got %q", got)
	}
	// The verdict stays for the board.
	if v, err := grade.ReadVerdict(p.root, tid); err != nil || v.Verdict != grade.Satisfied {
		t.Errorf("verdict = %+v, %v", v, err)
	}
	if got := moves(t, p.root); got[len(got)-1] != "grading>review satisfied (1/1 criteria met)" {
		t.Errorf("events = %q", got)
	}
}

func TestStaleIdleWaits(t *testing.T) {
	p := newProject(t, 3)
	p.core.After("terminal.send", nil) // the grader never takes up its prompt
	p.step(t)
	g := p.graders(t)[0]
	if d := p.step(t); d != "" || p.graderRuns() != 1 {
		t.Fatalf("stale idle: %q, runs %d", d, p.graderRuns())
	}
	// It works a turn and goes idle without a verdict: that counts.
	if err := p.core.SetStatus(g.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	p.answer(t, "")
	if d := p.step(t); !strings.HasPrefix(d, "no verdict written; retrying") {
		t.Errorf("detail = %q", d)
	}
}

func TestNeedsRevisionThenSatisfied(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	p.answer(t, revise)
	if d := p.step(t); d != "" {
		t.Errorf("detail = %q", d)
	}
	tk := p.ticket(t)
	if tk.Status != ticket.InProgress || tk.Attempts != 1 {
		t.Fatalf("ticket %s attempts %d", tk.Status, tk.Attempts)
	}
	sent := p.core.Sent(p.worker)
	if len(sent) != 1 {
		t.Fatalf("worker got %q", sent)
	}
	if !strings.HasPrefix(sent[0], "rotor: revision attempt 1/3.") || !strings.HasSuffix(sent[0], "\n\nTestIt fails:\n  want 2, got 3") {
		t.Errorf("feedback = %q", sent[0])
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("grader left: %+v", gs)
	}

	// The worker fixes it and submits again: a new round, a new grader.
	p.submit(t)
	p.step(t)
	if p.graderRuns() != 2 {
		t.Fatalf("grader runs = %d", p.graderRuns())
	}
	if _, err := os.Stat(grade.VerdictPath(p.root, tid)); !os.IsNotExist(err) {
		t.Errorf("last round's verdict not cleared: %v", err)
	}
	p.answer(t, satisfied)
	p.step(t)
	if tk := p.ticket(t); tk.Status != ticket.Review || tk.Attempts != 1 {
		t.Errorf("ticket %s attempts %d", tk.Status, tk.Attempts)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
	want := []string{
		"in-progress>grading ",
		"grading>in-progress needs revision (0/1 criteria met), attempt 1/3",
		"in-progress>grading ",
		"grading>review satisfied (1/1 criteria met)",
	}
	if got := moves(t, p.root); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
}

func TestAttemptsExhausted(t *testing.T) {
	p := newProject(t, 1)
	p.step(t)
	p.answer(t, revise)
	p.step(t)
	if tk := p.ticket(t); tk.Status != ticket.InProgress || tk.Attempts != 1 {
		t.Fatalf("ticket %s attempts %d", tk.Status, tk.Attempts)
	}
	p.submit(t)
	p.step(t)
	p.answer(t, revise)
	p.step(t)
	tk := p.ticket(t)
	if tk.Status != ticket.Failed || tk.Attempts != 1 {
		t.Errorf("ticket %s attempts %d", tk.Status, tk.Attempts)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q, want only the first feedback", got)
	}
	got := moves(t, p.root)
	if last := got[len(got)-1]; last != "grading>failed needs revision after 1 attempts (max_attempts 1): TestIt fails:" {
		t.Errorf("last event = %q", last)
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("grader left: %+v", gs)
	}
}

func TestFailedVerdict(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	p.answer(t, `{"verdict":"failed","criteria":[{"text":"it works","met":false}],"feedback":"wrong design"}`)
	p.step(t)
	if tk := p.ticket(t); tk.Status != ticket.Failed {
		t.Errorf("ticket %s", tk.Status)
	}
	got := moves(t, p.root)
	if last := got[len(got)-1]; last != "grading>failed grader: failed (0/1 criteria met): wrong design" {
		t.Errorf("last event = %q", last)
	}
}

func TestInvalidVerdictRetriesThenFails(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	first := p.graders(t)[0].Address
	p.answer(t, `{"verdict":"satisfied","criteria":[]}`)
	detail := p.step(t)
	gs := p.graders(t)
	if len(gs) != 1 || gs[0].Address == first || !gs[0].Live() {
		t.Fatalf("graders = %+v", gs)
	}
	if !strings.Contains(detail, "invalid verdict") || !strings.HasSuffix(detail, "retrying with grader "+gs[0].Address) {
		t.Errorf("detail = %q", detail)
	}
	if prompt := p.core.Sent(gs[0].Address); len(prompt) != 1 || !strings.Contains(prompt[0], "no criteria") {
		t.Errorf("retry prompt = %q", prompt)
	}
	if tk := p.ticket(t); tk.Status != ticket.Grading {
		t.Fatalf("ticket %s", tk.Status)
	}

	// The second grader exits without writing anything.
	if err := p.core.Finish(gs[0].Address, 0); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if tk := p.ticket(t); tk.Status != ticket.Failed {
		t.Errorf("ticket %s", tk.Status)
	}
	got := moves(t, p.root)
	if last := got[len(got)-1]; last != "grading>failed grader gave no usable verdict twice: no verdict written" {
		t.Errorf("last event = %q", last)
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("grader left: %+v", gs)
	}
	if p.graderRuns() != 2 {
		t.Errorf("grader runs = %d", p.graderRuns())
	}
}

func TestWorkerBusyRetriesFeedbackOnce(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	p.answer(t, revise)
	if err := p.core.SetStatus(p.worker, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.grader().Grade(t.Context(), tid); err == nil || !strings.Contains(err.Error(), "send feedback") {
		t.Fatalf("err = %v", err)
	}
	if tk := p.ticket(t); tk.Status != ticket.Grading {
		t.Fatalf("ticket %s", tk.Status)
	}
	if err := p.core.SetStatus(p.worker, idle); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if tk := p.ticket(t); tk.Status != ticket.InProgress {
		t.Fatalf("ticket %s", tk.Status)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
	if p.graderRuns() != 1 {
		t.Errorf("grader runs = %d", p.graderRuns())
	}
}

func TestFeedbackToWorkerDoneUnseen(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	p.answer(t, revise)
	if err := p.core.SetStatus(p.worker, &hc.Status{State: hc.StatusDone}); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
}

func TestWorkerGoneStillRevises(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	p.answer(t, revise)
	if err := p.core.Finish(p.worker, 1); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if tk := p.ticket(t); tk.Status != ticket.InProgress || tk.Attempts != 1 {
		t.Errorf("ticket %s attempts %d", tk.Status, tk.Attempts)
	}
	got := moves(t, p.root)
	if last := got[len(got)-1]; !strings.HasSuffix(last, "worker "+p.worker+" is gone, feedback saved for the next worker") {
		t.Errorf("last event = %q", last)
	}
	// The redispatched worker gets it (dispatch.LostFeedbackNote).
	want := grade.Feedback(1, 3, "TestIt fails:\n  want 2, got 3")
	if saved, err := ticket.PendingFeedback(p.root, tid); err != nil || saved != want {
		t.Errorf("saved feedback = %q, %v; want %q", saved, err, want)
	}
}

func TestWorkerSentFeedbackSavesNothing(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	p.answer(t, revise)
	p.step(t)
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
	if saved, _ := ticket.PendingFeedback(p.root, tid); saved != "" {
		t.Errorf("saved feedback = %q", saved)
	}
}

// A board killed after sending the feedback but before moving the ticket: the next step moves it
// without sending again.
func TestResumeAfterFeedbackSent(t *testing.T) {
	p := newProject(t, 3)
	p.step(t)
	p.answer(t, revise)
	rec, err := grade.LoadRecord(p.root, tid)
	if err != nil {
		t.Fatal(err)
	}
	rec.Done, rec.Sent = true, true
	testutil.WriteFile(t, p.root, ".rotor/graders/00001-09.json", fmt.Sprintf(
		`{"round": %d, "terminal": %q, "tab": %q, "turn": %d, "done": true, "sent": true}`,
		rec.Round, rec.Terminal, rec.Tab, rec.Turn))
	p.step(t)
	if tk := p.ticket(t); tk.Status != ticket.InProgress || tk.Attempts != 1 {
		t.Errorf("ticket %s attempts %d", tk.Status, tk.Attempts)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("worker got %q", got)
	}
}

// board is one board process's reconciler with the real grade hook: a fresh one per "restart",
// sharing only the disk and the core.
func (p *project) board() *reconcile.Reconciler {
	g := p.grader()
	return &reconcile.Reconciler{Config: p.cfg, Core: p.core, Git: gitx.Git{}, Effects: reconcile.Live{D: g.D}, Grader: g}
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

func TestRestartMidGradeTakesNoDuplicateActions(t *testing.T) {
	p := newProject(t, 3)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00001/09"}) {
		t.Fatalf("board 1 did %q", got)
	}
	// While the grader works, restarted boards do nothing.
	for i := range 2 {
		if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || len(pass.Next) != 0 {
			t.Fatalf("restart %d did %q, next %v", i, done(pass), pass.Next)
		}
	}
	p.answer(t, revise)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00001/09"}) {
		t.Fatalf("after verdict: %q", got)
	}
	// The ticket is back in progress with a live worker: nothing more to do, however often the
	// board restarts.
	for i := range 2 {
		if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || len(pass.Next) != 0 {
			t.Fatalf("restart %d did %q, next %v", i, done(pass), pass.Next)
		}
	}
	p.submit(t)
	p.board().Pass(t.Context())
	p.answer(t, satisfied)
	p.board().Pass(t.Context())
	if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 {
		t.Fatalf("after review: %q", done(pass))
	}
	if tk := p.ticket(t); tk.Status != ticket.Review {
		t.Errorf("ticket %s", tk.Status)
	}
	if p.graderRuns() != 2 || len(p.core.Sent(p.worker)) != 1 {
		t.Errorf("grader runs %d, worker sends %d", p.graderRuns(), len(p.core.Sent(p.worker)))
	}
	want := []string{
		"in-progress>grading ",
		"> grade: grader t3",
		"grading>in-progress needs revision (0/1 criteria met), attempt 1/3",
		"in-progress>grading ",
		"> grade: grader t5",
		"grading>review satisfied (1/1 criteria met)",
	}
	if got := moves(t, p.root); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
}
