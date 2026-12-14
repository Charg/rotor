package review_test

import (
	"context"
	"encoding/json"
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
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const serial = 2

var jid = ticket.JobID(serial)

var idle = &hc.Status{State: hc.StatusIdle}

const (
	noFindings = `{"findings": []}`
	approved   = `{"verdict": "approved", "findings": [
		{"id": "F1", "reviewer": "design", "severity": "advisory", "title": "Name it better", "file": "x.go", "line": 1}]}`
	changes = `{"verdict": "changes_requested", "findings": [
		{"id": "F1", "reviewer": "correctness", "severity": "blocking", "title": "Off by one", "file": "x.go", "line": 2,
		 "detail": "The loop stops early.", "evidence": "TestEdge fails", "fix": "Use <=."},
		{"id": "F2", "reviewer": "design", "severity": "advisory", "title": "Name it better"},
		{"id": "F3", "reviewer": "correctness", "severity": "rejected", "title": "Style", "reason": "taste"}]}`
)

// rproject is a repository with job 00002, whose branch is one commit ahead of main, in review:
// its worker is idle, and reviewers and judges boot idle and start working when prompted. Tests
// play the agents' part with answer.
type rproject struct {
	root   string
	data   string // apart from root, so a state path built from Root fails
	cfg    config.Config
	core   *hctest.Fake
	app    *apptest.Fake
	worker string
	sha    string
}

func newProject(t *testing.T, reviewers ...string) *rproject {
	t.Helper()
	root := testutil.GitRepo(t)
	cfg := config.Default(root)
	data := t.TempDir()
	cfg.Data = data
	cfg.Project = "proj"
	cfg.Grader.Command = []string{"grader-agent", "--session-id", config.SessionPlaceholder}
	cfg.Review.Judge.Command = []string{"judge-agent", "--session-id", config.SessionPlaceholder}
	cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	if len(reviewers) > 0 {
		off := false
		for _, d := range config.DefaultReviewers {
			if !slices.Contains(reviewers, d.Name) {
				cfg.ReviewerConfigs = append(cfg.ReviewerConfigs, config.ReviewerConfig{Name: d.Name, Enabled: &off})
			}
		}
	}
	p := &rproject{root: root, data: data, cfg: cfg, core: hctest.New(), app: apptest.New()}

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
		if rp.Labels[hc.LabelReviewer] == "" {
			return
		}
		terms, err := p.core.List(context.Background(), hc.ListParams{Labels: rp.Labels})
		if err != nil || len(terms) == 0 {
			panic(fmt.Sprint("reviewer not found: ", err))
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
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: jid.String(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	p.worker = w.Address
	if err := p.core.SetStatus(w.Address, idle); err != nil {
		t.Fatal(err)
	}

	branch := "rotor/00002-feat"
	testutil.Git(t, root, "checkout", "-q", "-b", branch)
	testutil.WriteFile(t, root, "x.go", "package x\n")
	testutil.Git(t, root, "add", "x.go")
	testutil.Git(t, root, "commit", "-q", "-m", "feat: x\n\nRotor-Ticket: 00002/01")
	p.sha = testutil.Git(t, root, "rev-parse", "HEAD")
	testutil.Git(t, root, "checkout", "-q", "main")

	testutil.WriteFile(t, data, "jobs/feat-00002/spec.md", fmt.Sprintf(
		"---\nstatus: in-progress\nattempts: 1\nworker: %s\nbranch: %s\nworktree: /wt/00002\n---\n# Feature two\n", w.Address, branch))
	testutil.WriteFile(t, data, "jobs/feat-00002/issues/01-t1.md",
		"---\ntitle: T1\nstatus: done\n---\n\n# 01\n\n## Acceptance criteria\n- [ ] it works\n")
	p.toReview(t)
	return p
}

// toReview is the worker submitting the job and its grade coming back satisfied.
func (p *rproject) toReview(t *testing.T) {
	t.Helper()
	for _, step := range []struct {
		from, to ticket.Status
		actor    ticket.Actor
	}{{ticket.InProgress, ticket.Grading, ticket.Worker}, {ticket.Grading, ticket.Review, ticket.Rotor}} {
		if _, _, err := job.Transition(p.data, job.Request{Serial: serial, From: step.from, To: step.to, Actor: step.actor}); err != nil {
			t.Fatal(err)
		}
	}
}

func (p *rproject) dispatcher() *dispatch.Dispatcher {
	return &dispatch.Dispatcher{
		Config: p.cfg, Core: p.core, App: p.app, Git: gitx.Git{},
		Poll: time.Millisecond, BootTimeout: 2 * time.Second, ShowTimeout: 200 * time.Millisecond,
	}
}

func (p *rproject) stage() *review.Stage { return &review.Stage{D: p.dispatcher()} }

func (p *rproject) step(t *testing.T) string {
	t.Helper()
	detail, err := p.stage().Review(t.Context(), jid)
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if detail != "" {
		// As the reconciler's executor logs it.
		if err := events.Append(p.data, events.Event{Ticket: jid.String(), Actor: string(ticket.Rotor), Detail: "review: " + detail}); err != nil {
			t.Fatal(err)
		}
	}
	return detail
}

func (p *rproject) status(t *testing.T) ticket.Status {
	t.Helper()
	f, err := job.Find(p.data, serial)
	if err != nil {
		t.Fatal(err)
	}
	return f.Status
}

// agents returns the live review terminals (reviewers and the judge) by reviewer name.
func (p *rproject) agents(t *testing.T) map[string]hc.Terminal {
	t.Helper()
	terms, err := p.core.List(t.Context(), hc.ListParams{Labels: map[string]string{hc.LabelJob: jid.String()}})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]hc.Terminal{}
	for _, term := range terms {
		name := term.Label(hc.LabelReviewer)
		if name == "" {
			continue
		}
		if _, dup := out[name]; dup {
			t.Fatalf("two live agents for %s", name)
		}
		out[name] = term
	}
	return out
}

func (p *rproject) names(t *testing.T) []string {
	t.Helper()
	var out []string
	for name := range p.agents(t) {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// runs counts the agents started, by reviewer name.
func (p *rproject) runs() map[string]int {
	out := map[string]int{}
	for _, c := range p.core.CallsTo("terminal.run") {
		if name := c.(hc.RunParams).Labels[hc.LabelReviewer]; name != "" {
			out[name]++
		}
	}
	return out
}

// answer plays agent name: it writes data to its output file ("" writes nothing) and goes idle.
func (p *rproject) answer(t *testing.T, name, data string) {
	t.Helper()
	term, ok := p.agents(t)[name]
	if !ok {
		t.Fatalf("no live %s: %v", name, p.names(t))
	}
	if data != "" {
		testutil.WriteFile(t, p.data, "state/findings/00002-"+name+".json", data)
	}
	if err := p.core.SetStatus(term.Address, idle); err != nil {
		t.Fatal(err)
	}
}

func (p *rproject) tabs() []string {
	var out []string
	for _, s := range p.app.Layout().Spaces {
		for _, tb := range s.Tabs {
			out = append(out, tb.Name)
		}
	}
	return out
}

func (p *rproject) reviewWorktrees(t *testing.T) []string {
	t.Helper()
	paths, err := gitx.Git{}.Worktrees(t.Context(), p.root)
	if err != nil {
		t.Fatal(err)
	}
	return dispatch.ReviewWorktrees(p.cfg, serial, paths)
}

func (p *rproject) lastEvent(t *testing.T) events.Event {
	t.Helper()
	evs, err := events.Read(p.data)
	if err != nil || len(evs) == 0 {
		t.Fatalf("events: %v, %d", err, len(evs))
	}
	return evs[len(evs)-1]
}

// Every reviewer starts at once, each in a worktree of its own at the branch's head; the judge
// starts only once they have all reported; an approval moves the job to merging and leaves the
// report and the round files.
func TestStageApproved(t *testing.T) {
	p := newProject(t)
	detail := p.step(t)
	want := []string{"correctness", "design", "performance", "security", "tests"}
	if got := p.names(t); !slices.Equal(got, want) {
		t.Fatalf("agents = %v", got)
	}
	for _, name := range want {
		if !strings.Contains(detail, "reviewer "+name+" ") {
			t.Errorf("detail %q doesn't name %s", detail, name)
		}
		term := p.agents(t)[name]
		if term.Label(hc.LabelRole) != hc.RoleReviewer || term.Label(hc.LabelProject) != "proj" {
			t.Errorf("%s labels = %v", name, term.Labels)
		}
		wt := dispatch.ReviewWorktree(p.cfg, serial, name)
		if head := testutil.Git(t, wt, "rev-parse", "HEAD"); head != p.sha {
			t.Errorf("%s's worktree is at %s, want %s", name, head, p.sha)
		}
		sent := p.core.Sent(term.Address)
		if len(sent) != 1 || !strings.Contains(sent[0], p.sha) || !strings.Contains(sent[0], "state/findings/00002-"+name+".json") {
			t.Errorf("%s's prompt = %q", name, sent)
		}
		rec, err := review.LoadRecord(p.data, serial, name)
		if err != nil || rec.Round != 1 || rec.SHA != p.sha || rec.State != review.Running || rec.Session == "" {
			t.Errorf("%s's record = %+v, %v", name, rec, err)
		}
		if !strings.Contains(detail, ", session "+rec.Session) {
			t.Errorf("detail %q lacks %s's session", detail, name)
		}
	}
	if !slices.Contains(p.tabs(), "r-00002-security") {
		t.Errorf("tabs = %v", p.tabs())
	}

	// While they work, a step starts nothing.
	if d := p.step(t); d != "" {
		t.Errorf("busy step = %q", d)
	}
	for i, name := range want {
		p.answer(t, name, noFindings)
		p.step(t)
		if _, ok := p.agents(t)[review.Judge]; ok != (i == len(want)-1) {
			t.Fatalf("after %d reviewers the judge is running: %v", i+1, ok)
		}
		if _, err := os.Stat(review.RoundPath(p.data, serial, name, 1)); err != nil {
			t.Errorf("%s's round file: %v", name, err)
		}
	}
	if got := p.names(t); !slices.Equal(got, []string{review.Judge}) {
		t.Fatalf("agents = %v, want only the judge", got)
	}
	if got := p.reviewWorktrees(t); len(got) != 1 || !strings.HasSuffix(got[0], "-review-judge") {
		t.Errorf("review worktrees = %v, want only the judge's", got)
	}
	judge := p.agents(t)[review.Judge]
	if judge.Label(hc.LabelRole) != hc.RoleJudge || !slices.Contains(p.tabs(), "j-00002") {
		t.Errorf("judge labels %v, tabs %v", judge.Labels, p.tabs())
	}
	if run := p.core.CallsTo("terminal.run"); run[len(run)-1].(hc.RunParams).Argv[0] != "judge-agent" {
		t.Errorf("judge ran %v", run[len(run)-1])
	}

	p.answer(t, review.Judge, approved)
	p.step(t)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	if e := p.lastEvent(t); e.To != string(ticket.Merging) || !strings.Contains(e.Detail, "approved: 1 advisory") {
		t.Errorf("last event = %+v", e)
	}
	rep, ok, err := review.LoadReport(p.data, serial)
	if err != nil || !ok || rep.SHA != p.sha || rep.Round != 1 || len(rep.Reviewers) != 5 || rep.Verdict != review.Approved {
		t.Errorf("report = %+v, %v, %v", rep, ok, err)
	}
	for _, name := range append(want, review.Judge) {
		if _, err := os.Stat(review.RoundPath(p.data, serial, name, 1)); err != nil {
			t.Errorf("%s's round file: %v", name, err)
		}
		if _, err := os.Stat(review.RecordPath(p.data, serial, name)); !os.IsNotExist(err) {
			t.Errorf("%s's record survives: %v", name, err)
		}
	}
	if got := p.names(t); len(got) != 0 {
		t.Errorf("agents left: %v", got)
	}
	if got := p.reviewWorktrees(t); len(got) != 0 {
		t.Errorf("review worktrees left: %v", got)
	}
	if got := p.runs(); len(got) != 6 || got["correctness"] != 1 || got[review.Judge] != 1 {
		t.Errorf("runs = %v", got)
	}

	// The start events name every session, so the cost digest finds them.
	evs, err := events.Read(p.data)
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]int{}
	for _, ref := range cost.Refs(evs, serial) {
		roles[ref.Role]++
	}
	if roles[cost.RoleReviewer] != 5 || roles[cost.RoleJudge] != 1 {
		t.Errorf("cost refs by role = %v", roles)
	}

	// Merged and reaped, the job keeps its report and round files.
	if _, _, err := job.Transition(p.data, job.Request{Serial: serial, From: ticket.Merging, To: ticket.Done, Actor: ticket.Rotor}); err != nil {
		t.Fatal(err)
	}
	if _, err := (reconcile.Live{D: p.dispatcher()}).Reap(t.Context(), jid); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{review.ReportPath(p.data, serial), review.RoundPath(p.data, serial, review.Judge, 1), review.RoundPath(p.data, serial, "tests", 1)} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("after reap: %v", err)
		}
	}
}

// Unusable findings get the reviewer once more; unusable twice, the reviewer counts as failed and
// the judge still runs, told so.
func TestStageUnusableFindingsRetryThenFail(t *testing.T) {
	p := newProject(t, "correctness", "security")
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.answer(t, "security", "")
	detail := p.step(t)
	if !strings.Contains(detail, "security: no findings written; retrying with reviewer security ") {
		t.Errorf("detail = %q", detail)
	}
	if got := p.runs(); got["security"] != 2 {
		t.Fatalf("runs = %v", got)
	}
	if sent := p.core.Sent(p.agents(t)["security"].Address); len(sent) != 1 || !strings.Contains(sent[0], "no findings written") {
		t.Errorf("retry prompt = %q", sent)
	}
	p.answer(t, "security", `{"findings": [{"severity": "critical", "title": "x"}]}`)
	detail = p.step(t)
	if !strings.Contains(detail, "security: reviewer gave no usable findings twice") {
		t.Errorf("detail = %q", detail)
	}
	judge, ok := p.agents(t)[review.Judge]
	if !ok {
		t.Fatalf("no judge: %v", p.names(t))
	}
	if sent := p.core.Sent(judge.Address); len(sent) != 1 || !strings.Contains(sent[0], "security") {
		t.Errorf("judge prompt = %q", sent)
	}
	p.answer(t, review.Judge, `{"verdict": "approved", "findings": []}`)
	p.step(t)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	rep, _, _ := review.LoadReport(p.data, serial)
	if failed := rep.FailedReviewers(); len(failed) != 1 || failed[0].Name != "security" {
		t.Errorf("failed reviewers = %+v", failed)
	}
	if e := p.lastEvent(t); !strings.Contains(e.Detail, "failed: security") {
		t.Errorf("last event = %+v", e)
	}
}

// A judge with no usable report twice fails the job.
func TestStageJudgeFailsTwice(t *testing.T) {
	p := newProject(t, "correctness")
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.step(t)
	p.answer(t, review.Judge, `{"verdict": "lgtm"}`)
	if d := p.step(t); !strings.Contains(d, "judge: invalid report") {
		t.Errorf("detail = %q", d)
	}
	p.answer(t, review.Judge, "")
	p.step(t)
	if got := p.status(t); got != ticket.Failed {
		t.Fatalf("status = %s", got)
	}
	if e := p.lastEvent(t); !strings.Contains(e.Detail, "the judge gave no usable report twice: no report written") {
		t.Errorf("last event = %+v", e)
	}
	if got := p.names(t); len(got) != 0 {
		t.Errorf("agents left: %v", got)
	}
	if got := p.reviewWorktrees(t); len(got) != 0 {
		t.Errorf("review worktrees left: %v", got)
	}
}

func (p *rproject) changesRequested(t *testing.T) {
	t.Helper()
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.step(t)
	p.answer(t, review.Judge, changes)
	p.step(t)
}

// Changes requested go to the worker (blocking, then advisory marked optional) and send the job
// back to in-progress without spending an attempt.
func TestStageChangesRequested(t *testing.T) {
	p := newProject(t, "correctness")
	p.changesRequested(t)
	f, err := job.Find(p.data, serial)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.InProgress || f.Attempts != 1 {
		t.Fatalf("status %s, attempts %d", f.Status, f.Attempts)
	}
	sent := p.core.Sent(p.worker)
	if len(sent) != 1 {
		t.Fatalf("worker got %q", sent)
	}
	for _, want := range []string{"send-back 1/2", review.ReportPath(p.data, serial), "## Blocking", "F1: Off by one (correctness, x.go:2)",
		"Evidence: TestEdge fails", "## Optional (advisory)", "F2: Name it better", "rotor job submit"} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("feedback lacks %q:\n%s", want, sent[0])
		}
	}
	if strings.Contains(sent[0], "Style") {
		t.Errorf("feedback carries a rejected finding:\n%s", sent[0])
	}
	if e := p.lastEvent(t); e.To != string(ticket.InProgress) || !strings.Contains(e.Detail, "changes requested, review round 1 (1/2 sent back): F1 Off by one") {
		t.Errorf("last event = %+v", e)
	}
}

// With the worker gone the findings wait for the next worker.
func TestStageChangesRequestedWorkerGone(t *testing.T) {
	p := newProject(t, "correctness")
	if err := p.core.Finish(p.worker, 0); err != nil {
		t.Fatal(err)
	}
	p.changesRequested(t)
	if got := p.status(t); got != ticket.InProgress {
		t.Fatalf("status = %s", got)
	}
	saved, err := ticket.PendingFeedback(p.data, jid)
	if err != nil || !strings.Contains(saved, "F1: Off by one") {
		t.Errorf("saved feedback = %q, %v", saved, err)
	}
	if e := p.lastEvent(t); !strings.Contains(e.Detail, "findings saved for the next worker") {
		t.Errorf("last event = %+v", e)
	}
}

// Past max_review_rounds send-backs the job fails, naming the report.
func TestStageMaxReviewRounds(t *testing.T) {
	p := newProject(t, "correctness")
	p.cfg.MaxReviewRounds = 1
	p.changesRequested(t)
	if got := p.status(t); got != ticket.InProgress {
		t.Fatalf("status = %s", got)
	}
	p.toReview(t)
	p.changesRequested(t)
	if got := p.status(t); got != ticket.Failed {
		t.Fatalf("status = %s", got)
	}
	if e := p.lastEvent(t); !strings.Contains(e.Detail, "max_review_rounds 1") || !strings.Contains(e.Detail, review.ReportPath(p.data, serial)) {
		t.Errorf("last event = %+v", e)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %d messages, want only round 1's", len(got))
	}
	for round := 1; round <= 2; round++ {
		if _, err := os.Stat(review.RoundPath(p.data, serial, review.Judge, round)); err != nil {
			t.Errorf("round %d's report: %v", round, err)
		}
	}
	if got := p.runs(); got["correctness"] != 2 || got[review.Judge] != 2 {
		t.Errorf("runs = %v", got)
	}
}

// A job back in review starts a new round: every reviewer again, and the previous report in the
// prompts.
func TestStageSecondRound(t *testing.T) {
	p := newProject(t, "correctness")
	p.changesRequested(t)
	p.toReview(t)
	p.step(t)
	term := p.agents(t)["correctness"]
	sent := p.core.Sent(term.Address)
	if len(sent) != 1 || !strings.Contains(sent[0], review.RoundPath(p.data, serial, review.Judge, 1)) {
		t.Errorf("round 2 prompt lacks round 1's report: %q", sent)
	}
	if rec, _ := review.LoadRecord(p.data, serial, "correctness"); rec.Round != 2 {
		t.Errorf("record = %+v", rec)
	}
}

// With review off a job in review goes straight to merging.
func TestStageDisabled(t *testing.T) {
	p := newProject(t)
	p.cfg.Review.Enabled = false
	p.step(t)
	if got := p.status(t); got != ticket.Merging {
		t.Fatalf("status = %s", got)
	}
	if got := p.runs(); len(got) != 0 {
		t.Errorf("runs = %v", got)
	}
}

func TestStageRejectsTicketsAndOtherStatuses(t *testing.T) {
	p := newProject(t)
	if _, err := p.stage().Review(t.Context(), ticket.ID{Job: serial, Number: 1}); err == nil {
		t.Error("reviewed a ticket")
	}
	if _, _, err := job.Transition(p.data, job.Request{Serial: serial, From: ticket.Review, To: ticket.Merging, Actor: ticket.Rotor}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.stage().Review(t.Context(), jid); err == nil || !strings.Contains(err.Error(), "not review") {
		t.Errorf("err = %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (p *rproject) board() *reconcile.Reconciler {
	s := p.stage()
	return &reconcile.Reconciler{Config: p.cfg, Core: p.core, Git: gitx.Git{}, Effects: reconcile.Live{D: s.D}, Reviewer: s}
}

func done(p reconcile.Pass) []string {
	var out []string
	for _, o := range p.Done {
		out = append(out, o.String())
	}
	return out
}

// Restarted boards neither start a second agent nor send the worker a second message.
func TestStageRestartTakesNoDuplicateActions(t *testing.T) {
	p := newProject(t, "correctness", "security")
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"review 00002"}) {
		t.Fatalf("board 1 did %q", got)
	}
	// Every reviewer works: restarted boards do nothing.
	if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 {
		t.Fatalf("restart did %q", done(pass))
	}
	p.answer(t, "correctness", noFindings)
	p.board().Pass(t.Context())
	// security works on; correctness is collected and not started again.
	if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 {
		t.Fatalf("restart did %q", done(pass))
	}
	if got := p.runs(); got["correctness"] != 1 || got["security"] != 1 || got[review.Judge] != 0 {
		t.Fatalf("runs = %v", got)
	}
	p.answer(t, "security", noFindings)
	p.board().Pass(t.Context())
	p.board().Pass(t.Context())
	if got := p.runs(); got[review.Judge] != 1 {
		t.Fatalf("runs = %v", got)
	}
	p.answer(t, review.Judge, changes)
	p.board().Pass(t.Context())
	if got := p.status(t); got != ticket.InProgress {
		t.Fatalf("status = %s", got)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Fatalf("worker got %q", got)
	}
}

// Paused, a review step that would start an agent waits; one that only collects does not.
func TestStagePausedWaits(t *testing.T) {
	p := newProject(t, "correctness", "security")
	testutil.WriteFile(t, p.data, "state/paused", "")
	pass := p.board().Pass(t.Context())
	if len(pass.Done) != 0 || len(p.runs()) != 0 {
		t.Fatalf("paused board did %q", done(pass))
	}
	if err := os.Remove(filepath.Join(p.data, "state/paused")); err != nil {
		t.Fatal(err)
	}
	p.board().Pass(t.Context())
	testutil.WriteFile(t, p.data, "state/paused", "")
	p.answer(t, "correctness", noFindings)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"review 00002"}) {
		t.Fatalf("paused board did %q, want correctness collected", got)
	}
	if _, err := os.Stat(review.RoundPath(p.data, serial, "correctness", 1)); err != nil {
		t.Errorf("correctness not collected: %v", err)
	}
	p.answer(t, "security", noFindings)
	p.board().Pass(t.Context())
	if _, err := os.Stat(review.RoundPath(p.data, serial, "security", 1)); err != nil {
		t.Errorf("security not collected: %v", err)
	}
	// Now only the judge is left to start: paused, it waits.
	if pass := p.board().Pass(t.Context()); len(pass.Done) != 0 || p.runs()[review.Judge] != 0 {
		t.Errorf("paused board did %q, runs %v", done(pass), p.runs())
	}
}

// A crash between sending the findings and moving the job: the next step moves it without
// sending again.
func TestStageResumeAfterFindingsSent(t *testing.T) {
	p := newProject(t, "correctness")
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.step(t)
	p.answer(t, review.Judge, changes)
	// The crashed step's effects, done by hand: the report kept, the judge's record marked sent.
	rep, err := review.ReadReport(review.FindingsPath(p.data, serial, review.Judge), map[string]bool{"correctness": true, "design": true})
	if err != nil {
		t.Fatal(err)
	}
	rep.Round, rep.SHA = 1, p.sha
	testutil.WriteFile(t, p.data, "state/reports/00002.json", mustJSON(t, rep))
	judge := p.agents(t)[review.Judge]
	if err := p.core.Finish(judge.Address, 0); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, p.data, "state/reviewers/00002-judge.json",
		fmt.Sprintf(`{"round": 1, "sha": %q, "state": "done", "sent": true}`, p.sha))
	p.step(t)
	if got := p.status(t); got != ticket.InProgress {
		t.Fatalf("status = %s", got)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Errorf("worker got %q", got)
	}
}

// A busy worker is an error, retried next pass; it then gets the findings once.
func TestStageWorkerBusyRetries(t *testing.T) {
	p := newProject(t, "correctness")
	p.step(t)
	p.answer(t, "correctness", noFindings)
	p.step(t)
	p.answer(t, review.Judge, changes)
	if err := p.core.SetStatus(p.worker, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.stage().Review(t.Context(), jid); err == nil || !strings.Contains(err.Error(), "send the findings") {
		t.Fatalf("err = %v", err)
	}
	if got := p.status(t); got != ticket.Review {
		t.Fatalf("status = %s", got)
	}
	if err := p.core.SetStatus(p.worker, idle); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if got := p.status(t); got != ticket.InProgress {
		t.Fatalf("status = %s", got)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Errorf("worker got %q", got)
	}
	if got := p.runs(); got[review.Judge] != 1 {
		t.Errorf("runs = %v", got)
	}
}
