package grade_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const fserial = 2

var fid = ticket.JobID(fserial)

func ftid(n int) ticket.ID { return ticket.ID{Job: fserial, Number: n} }

const failedVerdict = `{"verdict":"failed","criteria":[{"text":"it works","met":false}],"feedback":"wrong design"}`

// fproject is a repository with job 00002 (tickets 01-03, each with a commit on the job
// branch) whose worker has submitted it, a fake core and app wired like herdr, and graders that
// boot idle and start working when prompted. Tests play the graders' part with answer.
type fproject struct {
	root    string
	data    string // apart from root, so a state path built from Root fails
	cfg     config.Config
	core    *hctest.Fake
	app     *apptest.Fake
	worker  string
	commits map[int]string
}

func newJobProject(t *testing.T, maxAttempts int) *fproject {
	t.Helper()
	root := testutil.GitRepo(t)
	cfg := config.Default(root)
	data := t.TempDir()
	cfg.Data = data
	cfg.Project, cfg.MaxAttempts = "proj", maxAttempts
	cfg.Grader.Command = []string{"grader-agent", "--flag"}
	cfg.Verify = []string{"just test"}
	p := &fproject{root: root, data: data, cfg: cfg, core: hctest.New(), app: apptest.New(), commits: map[int]string{}}

	created, err := p.app.NewSpace(t.Context(), app.NewSpace{Name: "proj", Tab: "mgmt"})
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, data, "state/app.json", `{"space_id": "`+created.Space+`"}`)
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
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: fid.String(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	p.worker = w.Address
	if err := p.core.SetStatus(w.Address, idle); err != nil {
		t.Fatal(err)
	}

	branch := "rotor/00002-feat"
	testutil.Git(t, root, "branch", branch)
	testutil.Git(t, root, "checkout", "-q", branch)
	for n := 1; n <= 3; n++ {
		testutil.Git(t, root, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("feat: %d\n\nRotor-Ticket: 00002/%02d", n, n))
		p.commits[n] = testutil.Git(t, root, "rev-parse", "HEAD")
	}
	testutil.Git(t, root, "checkout", "-q", "main")

	testutil.WriteFile(t, data, "jobs/feat-00002/spec.md", fmt.Sprintf(
		"---\nstatus: in-progress\nattempts: 0\nworker: %s\nbranch: %s\nworktree: /wt/00002\n---\n# Feature two\n", w.Address, branch))
	for n := 1; n <= 3; n++ {
		testutil.WriteFile(t, data, fmt.Sprintf("jobs/feat-00002/issues/%02d-t%d.md", n, n), fmt.Sprintf(
			"---\ntitle: T%d\nstatus: done\n---\n\n# %02d\n\n## Acceptance criteria\n- [ ] it works\n", n, n))
	}
	p.submit(t)
	return p
}

func (p *fproject) grader() *grade.Grader {
	return &grade.Grader{D: &dispatch.Dispatcher{
		Config: p.cfg, Core: p.core, App: p.app, Git: gitx.Git{},
		Poll: time.Millisecond, BootTimeout: 2 * time.Second, ShowTimeout: 200 * time.Millisecond,
	}}
}

// submit is the worker running `rotor job submit`.
func (p *fproject) submit(t *testing.T) {
	t.Helper()
	if _, _, err := job.Transition(p.data, job.Request{
		Serial: fserial, From: ticket.InProgress, To: ticket.Grading, Actor: ticket.Worker,
	}); err != nil {
		t.Fatal(err)
	}
}

// redo is the worker fixing ticket n and running `rotor ticket done`.
func (p *fproject) redo(t *testing.T, n int) {
	t.Helper()
	if _, _, err := ticket.Transition(p.data, ticket.Request{
		ID: ftid(n), From: ticket.Ready, To: ticket.Done, Actor: ticket.Worker,
	}); err != nil {
		t.Fatal(err)
	}
}

func (p *fproject) job(t *testing.T) *job.Job {
	t.Helper()
	f, err := job.Find(p.data, fserial)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (p *fproject) statuses(t *testing.T) string {
	t.Helper()
	f := p.job(t)
	out := string(f.Status)
	for _, tk := range f.Tickets {
		out += fmt.Sprintf(" %02d:%s", tk.ID.Number, tk.Status)
	}
	return out
}

// graders returns the grader terminals the core still has, by ticket number.
func (p *fproject) graders(t *testing.T) map[int]hc.Terminal {
	t.Helper()
	terms, err := p.core.List(t.Context(), hc.ListParams{All: true, Labels: map[string]string{hc.LabelRole: hc.RoleGrader}})
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]hc.Terminal{}
	for _, term := range terms {
		id, err := gradesID(term.Label(hc.LabelGrades))
		if err != nil {
			t.Fatalf("grader %s ticket label: %v", term.Address, err)
		}
		if _, dup := out[id.Number]; dup {
			t.Fatalf("two graders for %s", id)
		}
		out[id.Number] = term
	}
	return out
}

// gradesID parses a grader's hc.LabelGrades: a ticket, or the bare serial of the job itself (a
// whole-unit grader or a verify gate, number 0).
func gradesID(label string) (ticket.ID, error) {
	if serial, err := job.ParseSerial(label); err == nil {
		return ticket.JobID(serial), nil
	}
	return ticket.ParseID(label)
}

// gateRunning plays the job's verify gate, just started: it is running the verify commands.
func (p *fproject) gateRunning(t *testing.T) {
	t.Helper()
	g, ok := p.graders(t)[0]
	if !ok || !g.Live() {
		t.Fatalf("no live verify gate: %+v", p.graders(t))
	}
	if err := p.core.SetStatus(g.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
}

// gate plays the job's running verify gate: `rotor grade verify` writes verdict and exits.
func (p *fproject) gate(t *testing.T, verdict string) {
	t.Helper()
	g, ok := p.graders(t)[0]
	if !ok || !g.Live() {
		t.Fatalf("no live verify gate: %+v", p.graders(t))
	}
	testutil.WriteFile(t, p.data, "state/verdicts/00002.json", verdict)
	code := 0
	if !strings.Contains(verdict, `"satisfied"`) {
		code = 1
	}
	if err := p.core.Finish(g.Address, code); err != nil {
		t.Fatal(err)
	}
}

// Verify gate verdicts, as `rotor grade verify` writes them.
const (
	verifyPassed = `{"verdict":"satisfied","criteria":[{"text":"` + "`just test`" + ` passes","met":true}]}`
	verifyFailed = `{"verdict":"needs_revision","criteria":[{"text":"` + "`just test`" + ` passes","met":false}],` +
		`"feedback":"Verify command ` + "`just test`" + ` failed:\n--- FAIL: TestIt"}`
)

// runs counts graders started, by ticket number.
func (p *fproject) runs() map[int]int {
	out := map[int]int{}
	for _, c := range p.core.CallsTo("terminal.run") {
		rp := c.(hc.RunParams)
		if rp.Labels[hc.LabelRole] == hc.RoleGrader {
			id, _ := gradesID(rp.Labels[hc.LabelGrades])
			out[id.Number]++
		}
	}
	return out
}

// graderRuns counts graders started.
func (p *fproject) graderRuns() int {
	n := 0
	for _, v := range p.runs() {
		n += v
	}
	return n
}

// answer plays ticket n's running grader: it writes verdict ("" writes nothing) and goes idle.
func (p *fproject) answer(t *testing.T, n int, verdict string) {
	t.Helper()
	g, ok := p.graders(t)[n]
	if !ok || !g.Live() {
		t.Fatalf("no live grader for %02d: %+v", n, p.graders(t))
	}
	if verdict != "" {
		testutil.WriteFile(t, p.data, fmt.Sprintf("state/verdicts/00002-%02d.json", n), verdict)
	}
	if err := p.core.SetStatus(g.Address, idle); err != nil {
		t.Fatal(err)
	}
}

func (p *fproject) step(t *testing.T) string {
	t.Helper()
	detail, err := p.grader().Grade(t.Context(), fid)
	if err != nil {
		t.Fatalf("grade: %v", err)
	}
	return detail
}

func (p *fproject) tabs() []string {
	var out []string
	for _, s := range p.app.Layout().Spaces {
		for _, tb := range s.Tabs {
			out = append(out, tb.Name)
		}
	}
	return out
}

func TestJobSatisfied(t *testing.T) {
	p := newJobProject(t, 3)
	testutil.WriteFile(t, p.data, "state/verdicts/00002-01.json", revise) // stale, from nowhere
	// The job's worktree holds a slot: its graders work there, so they get it.
	if err := slot.Claim(p.data, slot.Record{Slot: 7, Worktree: "/wt/00002", Job: "00002"}); err != nil {
		t.Fatal(err)
	}

	detail := p.step(t)
	gs := p.graders(t)
	if len(gs) != 3 {
		t.Fatalf("graders = %+v, want one per ticket", gs)
	}
	for n := 1; n <= 3; n++ {
		g := gs[n]
		if !strings.Contains(detail, fmt.Sprintf("grader %s for 00002/%02d", g.Address, n)) {
			t.Errorf("detail %q lacks grader %s for %02d", detail, g.Address, n)
		}
		if g.Label(hc.LabelProject) != "proj" || g.Label(hc.LabelJob) != "00002" || g.Label(app.LabelTab) == "" {
			t.Errorf("grader %02d labels = %v", n, g.Labels)
		}
		if tab := fmt.Sprintf("g-00002-%02d", n); !slices.Contains(p.tabs(), tab) {
			t.Errorf("tabs = %q, want %s", p.tabs(), tab)
		}
		prompt := p.core.Sent(g.Address)
		if len(prompt) != 1 {
			t.Fatalf("grader %02d got %q", n, prompt)
		}
		for _, want := range []string{
			fmt.Sprintf("ticket 00002/%02d: T%d", n, n), "job 00002: Feature two", p.job(t).Tickets[n-1].Path,
			p.job(t).Path, "git show " + p.commits[n], "git diff main...HEAD", "`just test`",
			grade.VerdictPath(p.data, ftid(n)), job.ResultPath(p.data, fserial), "/wt/00002", "rotor/00002-feat", `rotor concern "<title>"`,
		} {
			if !strings.Contains(prompt[0], want) {
				t.Errorf("grader %02d prompt lacks %q:\n%s", n, want, prompt[0])
			}
		}
		for m := 1; m <= 3; m++ {
			if m != n && strings.Contains(prompt[0], p.commits[m]) {
				t.Errorf("grader %02d prompt names ticket %02d's commit", n, m)
			}
		}
	}
	run := p.core.CallsTo("terminal.run")
	if rp := run[len(run)-1].(hc.RunParams); rp.Cwd != "/wt/00002" || rp.Env[grade.EnvVerdict] != grade.VerdictPath(p.data, ftid(3)) || rp.Env[grade.EnvGrading] != "00002/03" ||
		rp.Env[dispatch.EnvSlot] != "7" {
		t.Errorf("run = %+v", rp)
	}
	if _, err := os.Stat(grade.VerdictPath(p.data, ftid(1))); !os.IsNotExist(err) {
		t.Errorf("stale verdict not removed: %v", err)
	}

	// Still working: nothing to do.
	if d := p.step(t); d != "" {
		t.Fatalf("while working: %q", d)
	}
	// Two finish: their graders go, the job waits for the third.
	p.answer(t, 1, satisfied)
	p.answer(t, 3, satisfied)
	p.step(t)
	if gs := p.graders(t); len(gs) != 1 || gs[2].Address == "" {
		t.Errorf("graders = %+v, want only 02's", gs)
	}
	if got := p.statuses(t); got != "grading 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	p.answer(t, 2, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "review 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("graders left: %+v", gs)
	}
	if len(p.tabs()) != 1 {
		t.Errorf("tabs = %q, want only mgmt", p.tabs())
	}
	for _, id := range []ticket.ID{ftid(1), ftid(2), ftid(3), fid} {
		if _, err := os.Stat(grade.RecordPath(p.data, id)); !os.IsNotExist(err) {
			t.Errorf("record %s left: %v", id, err)
		}
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("worker got %q", got)
	}
	if want := map[int]int{1: 1, 2: 1, 3: 1}; !maps(p.runs(), want) {
		t.Errorf("runs = %v", p.runs())
	}
	if got := moves(t, p.data); got[len(got)-1] != "grading>review satisfied: 3 tickets, 3/3 criteria met" {
		t.Errorf("events = %q", got)
	}
}

func TestJobRevisionGroupsFeedbackAndReopens(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, satisfied)
	p.answer(t, 2, revise)
	p.answer(t, 3, `{"verdict":"needs_revision","criteria":[{"text":"it works","met":false}],"feedback":"three is off"}`)
	p.step(t)

	if got := p.statuses(t); got != "in-progress 01:done 02:ready 03:ready" {
		t.Errorf("statuses = %s", got)
	}
	if f := p.job(t); f.Attempts != 1 {
		t.Errorf("attempts = %d", f.Attempts)
	}
	sent := p.core.Sent(p.worker)
	if len(sent) != 1 {
		t.Fatalf("worker got %q", sent)
	}
	want := grade.JobFeedback(1, 3, []grade.TicketFeedback{
		{ID: ftid(2), Title: "T2", Feedback: "TestIt fails:\n  want 2, got 3"},
		{ID: ftid(3), Title: "T3", Feedback: "three is off"},
	})
	if sent[0] != want {
		t.Errorf("feedback =\n%s\nwant\n%s", sent[0], want)
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("graders left: %+v", gs)
	}
	got := moves(t, p.data)
	wantTail := []string{
		"done>ready needs revision: job 00002 attempt 1/3",
		"done>ready needs revision: job 00002 attempt 1/3",
		"grading>in-progress needs revision (1/3 criteria met), attempt 1/3: tickets 02, 03 back to ready",
	}
	if len(got) < 3 || !slices.Equal(got[len(got)-3:], wantTail) {
		t.Errorf("events = %q\nwant tail %q", got, wantTail)
	}

	// The worker fixes both and submits again: 01 keeps its verdict, so the verify gate runs
	// first, then 02 and 03 are graded again.
	p.redo(t, 2)
	p.redo(t, 3)
	p.submit(t)
	p.step(t)
	p.gate(t, verifyPassed)
	p.step(t)
	if want := map[int]int{0: 1, 1: 1, 2: 2, 3: 2}; !maps(p.runs(), want) {
		t.Fatalf("runs = %v", p.runs())
	}
	for n := 2; n <= 3; n++ {
		p.answer(t, n, satisfied)
	}
	p.step(t)
	if got := p.statuses(t); got != "review 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if got := moves(t, p.data); got[len(got)-1] != "grading>review satisfied: 3 tickets (01 kept from round 1), 3/3 criteria met" {
		t.Errorf("last event = %q", got[len(got)-1])
	}
	if f := p.job(t); f.Attempts != 1 {
		t.Errorf("attempts = %d", f.Attempts)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
}

func TestJobAttemptsExhausted(t *testing.T) {
	p := newJobProject(t, 1)
	p.step(t)
	p.answer(t, 1, satisfied)
	p.answer(t, 2, revise)
	p.answer(t, 3, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "in-progress 01:done 02:ready 03:done" {
		t.Fatalf("statuses = %s", got)
	}
	p.redo(t, 2)
	p.submit(t)
	p.step(t)
	p.gate(t, verifyPassed)
	p.step(t)
	p.answer(t, 2, revise)
	p.step(t)
	if got := p.statuses(t); got != "failed 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if f := p.job(t); f.Attempts != 1 {
		t.Errorf("attempts = %d", f.Attempts)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q, want only the first feedback", got)
	}
	got := moves(t, p.data)
	if last := got[len(got)-1]; last != "grading>failed needs revision after 1 attempts (max_attempts 1): 00002/02: TestIt fails:" {
		t.Errorf("last event = %q", last)
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("graders left: %+v", gs)
	}
}

func TestJobFailedBeatsRevision(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, revise)
	p.answer(t, 2, failedVerdict)
	p.answer(t, 3, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "failed 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("worker got %q", got)
	}
	got := moves(t, p.data)
	if last := got[len(got)-1]; last != "grading>failed grader: failed (1/3 criteria met): 00002/02: wrong design" {
		t.Errorf("last event = %q", last)
	}
}

func TestJobUnusableVerdictRetriesThenFails(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	first := p.graders(t)[2].Address
	p.answer(t, 1, satisfied)
	p.answer(t, 2, `{"verdict":"satisfied","criteria":[]}`)
	p.answer(t, 3, satisfied)
	detail := p.step(t)
	gs := p.graders(t)
	if len(gs) != 1 || gs[2].Address == first || !gs[2].Live() {
		t.Fatalf("graders = %+v", gs)
	}
	if !strings.Contains(detail, "00002/02: invalid verdict") || !strings.HasSuffix(detail, "retrying with grader "+gs[2].Address) {
		t.Errorf("detail = %q", detail)
	}
	if prompt := p.core.Sent(gs[2].Address); len(prompt) != 1 || !strings.Contains(prompt[0], "no criteria") {
		t.Errorf("retry prompt = %q", prompt)
	}
	if err := p.core.Finish(gs[2].Address, 0); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if got := p.statuses(t); got != "failed 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	got := moves(t, p.data)
	if last := got[len(got)-1]; last != "grading>failed grader: failed (2/2 criteria met): 00002/02: grader gave no usable verdict twice: no verdict written" {
		t.Errorf("last event = %q", last)
	}
	if want := map[int]int{1: 1, 2: 2, 3: 1}; !maps(p.runs(), want) {
		t.Errorf("runs = %v", p.runs())
	}
}

func TestJobWorkerGoneSavesFeedback(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, revise)
	p.answer(t, 2, satisfied)
	p.answer(t, 3, satisfied)
	if err := p.core.Finish(p.worker, 1); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if got := p.statuses(t); got != "in-progress 01:ready 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	got := moves(t, p.data)
	if last := got[len(got)-1]; !strings.HasSuffix(last, "worker "+p.worker+" is gone, feedback saved for the next worker") {
		t.Errorf("last event = %q", last)
	}
	want := grade.JobFeedback(1, 3, []grade.TicketFeedback{{ID: ftid(1), Title: "T1", Feedback: "TestIt fails:\n  want 2, got 3"}})
	if saved, err := ticket.PendingFeedback(p.data, fid); err != nil || saved != want {
		t.Errorf("saved feedback = %q, %v; want %q", saved, err, want)
	}
}

// A busy worker gets its feedback in the job's inbox, once, and the job goes back at once: no
// error, no retry.
func TestJobWorkerBusyQueuesFeedbackOnce(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, revise)
	p.answer(t, 2, satisfied)
	p.answer(t, 3, satisfied)
	if err := p.core.SetStatus(p.worker, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.grader().Grade(t.Context(), fid); err != nil {
		t.Fatalf("err = %v", err)
	}
	if got := p.statuses(t); got != "in-progress 01:ready 02:done 03:done" {
		t.Fatalf("statuses = %s", got)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("typed into a working worker: %q", got)
	}
	box := inbox.Dir(p.data, fid.Job)
	names, _ := inbox.Pending(box)
	if len(names) != 1 {
		t.Fatalf("inbox = %v", names)
	}
	want := grade.JobFeedback(1, 3, []grade.TicketFeedback{{ID: ftid(1), Title: "T1", Feedback: "TestIt fails:\n  want 2, got 3"}})
	if b, _ := os.ReadFile(filepath.Join(box, inbox.PendingDir, names[0])); strings.TrimSpace(string(b)) != want {
		t.Errorf("queued %q, want %q", b, want)
	}
	got := moves(t, p.data)
	if last := got[len(got)-1]; !strings.HasSuffix(last, "worker "+p.worker+" is working, feedback queued in its inbox") {
		t.Errorf("last event = %q", last)
	}
	if want := map[int]int{1: 1, 2: 1, 3: 1}; !maps(p.runs(), want) {
		t.Errorf("runs = %v", p.runs())
	}
}

// A board killed after the feedback went out and a ticket was reopened, but before the job
// moved: the next step finishes the job without sending again.
func TestJobResumeAfterFeedbackSent(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, revise)
	p.answer(t, 2, revise)
	p.answer(t, 3, satisfied)
	// The crashed step's effects, done by hand: the feedback went out, 01 was reopened.
	round, err := grade.Round(p.data, fid)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, p.data, "state/graders/00002.json", fmt.Sprintf(`{"round": %d, "terminal": "", "sent": true}`, round))
	if _, _, err := ticket.Transition(p.data, ticket.Request{
		ID: ftid(1), From: ticket.Done, To: ticket.Ready, Actor: ticket.Rotor,
	}); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if got := p.statuses(t); got != "in-progress 01:ready 02:ready 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("worker got %q", got)
	}
}

// fboard is one board process's reconciler with the real grade hook: a fresh one per "restart",
// sharing only the disk and the core.
func (p *fproject) board() *reconcile.Reconciler {
	g := p.grader()
	return &reconcile.Reconciler{Config: p.cfg, Core: p.core, Git: gitx.Git{}, Effects: reconcile.Live{D: g.D}, Grader: g}
}

// A restart while some graders are done and others are running starts only the missing graders.
func TestJobRestartStartsOnlyMissingGraders(t *testing.T) {
	p := newJobProject(t, 3)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00002"}) {
		t.Fatalf("board 1 did %q", got)
	}
	// While every grader works, restarted boards do nothing.
	if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || len(pass.Next) != 0 {
		t.Fatalf("restart did %q, next %v", done(pass), pass.Next)
	}
	// 01 finishes and is collected; 02 keeps working; 03's grader never came up, as if the board
	// died starting it: no record, and its terminal gone.
	p.answer(t, 1, satisfied)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"grade 00002"}) {
		t.Fatalf("after 01's verdict: %q", got)
	}
	if err := os.Remove(grade.RecordPath(p.data, ftid(3))); err != nil {
		t.Fatal(err)
	}
	lost := p.graders(t)[3].Address
	if err := p.core.Finish(lost, 1); err != nil {
		t.Fatal(err)
	}

	pass := p.board().Pass(t.Context())
	if got := done(pass); !slices.Equal(got, []string{"grade 00002"}) {
		t.Fatalf("restart did %q", got)
	}
	if want := map[int]int{1: 1, 2: 1, 3: 2}; !maps(p.runs(), want) {
		t.Fatalf("runs = %v, want only 03's grader again", p.runs())
	}
	gs := p.graders(t)
	if len(gs) != 2 || gs[3].Address == lost {
		t.Fatalf("graders = %+v, want 02's and a new 03's", gs)
	}
	// Now every remaining grader is busy: nothing to do.
	if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 {
		t.Fatalf("restart did %q", done(pass))
	}
	p.answer(t, 2, satisfied)
	p.answer(t, 3, satisfied)
	p.board().Pass(t.Context())
	if got := p.statuses(t); got != "review 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if want := map[int]int{1: 1, 2: 1, 3: 2}; !maps(p.runs(), want) {
		t.Errorf("runs = %v", p.runs())
	}
}

func maps(got, want map[int]int) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// TestGraderPromptsCheckAgentInstructions checks that the feature and bug graders revise work that
// creates a convention without recording it in the agent instructions, but not for missing gotchas.
func TestGraderPromptsCheckAgentInstructions(t *testing.T) {
	for name, prompt := range map[string]string{"feature": grade.JobPrompt, "bug": grade.BugPrompt} {
		for _, want := range []string{
			"creates or changes a convention future agents must follow", "`AGENTS.md`, or whichever file the repo uses",
			"nor wherever they say conventions go record it at HEAD",
			"the verdict is `needs_revision`", "feedback names the missing rule",
			"A one-off gotcha left out of the agent instructions is not a reason to revise",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s grader prompt lacks %q", name, want)
			}
		}
	}
}
