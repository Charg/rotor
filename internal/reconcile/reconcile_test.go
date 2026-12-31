package reconcile_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func id(serial int) ticket.ID { return ticket.JobID(serial) }

// writeJob writes job serial's spec in status with optional extra frontmatter lines.
func writeJob(t *testing.T, root string, serial int, status ticket.Status, extra ...string) {
	t.Helper()
	testutil.WriteFile(t, root, fmt.Sprintf("jobs/f%d-%05d/spec.md", serial, serial),
		fmt.Sprintf("---\nstatus: %s\n%s\n---\n\n# F%d\n", status, strings.Join(extra, "\n"), serial))
}

// writeTicket writes ticket n of job serial in status with optional extra frontmatter lines.
func writeTicket(t *testing.T, root string, serial, n int, status ticket.Status, extra ...string) {
	t.Helper()
	testutil.WriteFile(t, root, fmt.Sprintf("jobs/f%d-%05d/issues/%02d-t%d.md", serial, serial, n, n),
		fmt.Sprintf("---\ntitle: T%d\nstatus: %s\n%s\n---\n\n# T%d\n", n, status, strings.Join(extra, "\n"), n))
}

func status(t *testing.T, root string, serial int) ticket.Status {
	t.Helper()
	f, err := job.Find(root, serial)
	if err != nil {
		t.Fatal(err)
	}
	return f.Status
}

// worktreeOf is where job serial's worker's worktree goes under cfg.
func worktreeOf(cfg config.Config, serial int) string {
	return dispatch.JobPlanFor(cfg, &job.Job{Serial: serial}).Worktree
}

// fakeEffects records actions and fails those in fail.
type fakeEffects struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]error
	reap  string
}

func (f *fakeEffects) record(kind string, id ticket.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := kind + " " + id.String()
	f.calls = append(f.calls, call)
	return f.fail[call]
}

func (f *fakeEffects) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeEffects) Dispatch(_ context.Context, id ticket.ID, resume bool) error {
	if resume {
		return f.record("resume", id)
	}
	return f.record("dispatch", id)
}
func (f *fakeEffects) Redispatch(_ context.Context, id ticket.ID, _ string) error {
	return f.record("redispatch", id)
}

func (f *fakeEffects) Replace(_ context.Context, id ticket.ID, _ string) error {
	return f.record("replace", id)
}

func (f *fakeEffects) Reap(_ context.Context, id ticket.ID) (string, error) {
	return f.reap, f.record("reap", id)
}

func (f *fakeEffects) Fail(_ context.Context, id ticket.ID, _ string) error {
	return f.record("fail", id)
}

type hook struct {
	detail string
	calls  []ticket.ID
}

func (h *hook) Grade(_ context.Context, id ticket.ID) (string, error) {
	h.calls = append(h.calls, id)
	return h.detail, nil
}

func (h *hook) WatchMerge(_ context.Context, id ticket.ID) (string, error) {
	h.calls = append(h.calls, id)
	return h.detail, nil
}

func (h *hook) WatchFailed(_ context.Context, id ticket.ID) (string, error) {
	h.calls = append(h.calls, id)
	return h.detail, nil
}

type worktrees []string

func (w worktrees) Worktrees(context.Context, string) ([]string, error) { return w, nil }

// BranchExists: the fake repository has no job branches.
func (w worktrees) BranchExists(context.Context, string, string) (bool, error) { return false, nil }

// Dirty: the fake worktrees are clean.
func (w worktrees) Dirty(context.Context, string) (bool, error) { return false, nil }

func (w worktrees) Unmerged(context.Context, string, string) (int, error) { return 0, nil }

// The fake repository has no remote, and git can't diff its (missing) branches.
func (w worktrees) Remote(context.Context, string) (string, error) { return "", nil }
func (w worktrees) DefaultBranch(context.Context, string, string) (string, error) {
	return "main", nil
}
func (w worktrees) Rev(context.Context, string, string) (string, error) {
	return "", errors.New("no such branch")
}
func (w worktrees) DiffFiles(context.Context, string, string, string) ([]string, error) {
	return nil, errors.New("no such branch")
}

func newConfig(root string, maxWorkers int) config.Config {
	cfg := config.Default(root)
	cfg.Data = root
	cfg.Project, cfg.MaxWorkers = "proj", maxWorkers
	cfg.Worker.Command = []string{"claude"}
	return cfg
}

func detailsOf(t *testing.T, root string) []string {
	t.Helper()
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		if e.Actor != "rotor" {
			t.Errorf("event %+v not by rotor", e)
		}
		out = append(out, e.Ticket+" "+e.Detail)
	}
	return out
}

func TestPassLogsAndBacksOff(t *testing.T) {
	root := t.TempDir()
	writeJob(t, root, 1, ticket.Done)
	writeJob(t, root, 2, ticket.Ready)
	writeJob(t, root, 3, ticket.Ready)
	clock := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)
	fx := &fakeEffects{reap: "worktree 00001", fail: map[string]error{"dispatch 00002": errors.New("boom")}}
	r := &reconcile.Reconciler{
		Config: newConfig(root, 3), Core: hctest.New(), Effects: fx,
		Git: worktrees{root, worktreeOf(newConfig(root, 3), 1)},
		Now: func() time.Time { return clock },
	}

	p := r.Pass(t.Context())
	if p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fx.Calls(); !slices.Equal(got, []string{"reap 00001", "dispatch 00002", "dispatch 00003"}) {
		t.Fatalf("calls = %q", got)
	}
	if len(p.Done) != 3 || p.Done[1].Err == nil || p.Done[0].Err != nil || p.Done[2].Err != nil {
		t.Errorf("done = %+v", p.Done)
	}
	// The reap and the failure are logged; a successful dispatch logs its own transition.
	want := []string{"00001 reap: worktree 00001", "00002 dispatch failed: boom"}
	if got := detailsOf(t, root); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	// The failed job waits out its backoff (the fake effects changed nothing, so the reap and
	// other dispatch come up again).
	if !slices.ContainsFunc(p.Waiting, func(w reconcile.Wait) bool {
		return w.ID == id(2) && strings.Contains(w.Reason, "retrying at 15:00:30")
	}) {
		t.Errorf("waiting = %v", p.Waiting)
	}

	fx.calls = nil
	r.Pass(t.Context())
	if got := fx.Calls(); slices.Contains(got, "dispatch 00002") {
		t.Errorf("retried during backoff: %q", got)
	}
	clock = clock.Add(31 * time.Second)
	fx.calls = nil
	r.Pass(t.Context())
	if got := fx.Calls(); !slices.Contains(got, "dispatch 00002") {
		t.Errorf("not retried after backoff: %q", got)
	}
	// Second failure: the backoff doubles.
	if p := r.Pass(t.Context()); !slices.ContainsFunc(p.Waiting, func(w reconcile.Wait) bool {
		return w.ID == id(2) && strings.Contains(w.Reason, "retrying at 15:01:31")
	}) {
		t.Errorf("waiting = %v", p.Waiting)
	}
}

// repoWorktrees lists each repo's worktrees by its main checkout.
type repoWorktrees map[string][]string

func (w repoWorktrees) Worktrees(_ context.Context, root string) ([]string, error) {
	return w[root], nil
}
func (w repoWorktrees) BranchExists(context.Context, string, string) (bool, error) { return false, nil }
func (w repoWorktrees) Dirty(context.Context, string) (bool, error)                { return false, nil }
func (w repoWorktrees) Unmerged(context.Context, string, string) (int, error)      { return 0, nil }
func (w repoWorktrees) Remote(ctx context.Context, root string) (string, error) {
	return worktrees(nil).Remote(ctx, root)
}
func (w repoWorktrees) DefaultBranch(ctx context.Context, root, remote string) (string, error) {
	return worktrees(nil).DefaultBranch(ctx, root, remote)
}
func (w repoWorktrees) Rev(ctx context.Context, root, ref string) (string, error) {
	return worktrees(nil).Rev(ctx, root, ref)
}
func (w repoWorktrees) DiffFiles(ctx context.Context, root, base, branch string) ([]string, error) {
	return worktrees(nil).DiffFiles(ctx, root, base, branch)
}

// TestObserveEveryRepo: a pass lists the worktrees of every repo of the project, so a ready job's
// leftover worktree in its own repo is found (and, being clean with no commits, reaped) rather
// than dispatched over, while a job in the other repo is dispatched.
func TestObserveEveryRepo(t *testing.T) {
	root := t.TempDir()
	api := newConfig(root, 3)
	api.Root, api.WorktreeRoot = "/api", "/api-wt"
	web := config.Default("/web")
	web.WorktreeRoot = "/web-wt"
	p := config.NewProject(api, config.Repo{Name: "api", Config: api}, config.Repo{Name: "web", Config: web})
	writeJob(t, root, 1, ticket.Ready, "repo: web")
	writeJob(t, root, 2, ticket.Ready)
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: p.Primary().Config, Core: hctest.New(), Effects: fx,
		Git: repoWorktrees{"/api": {"/api"}, "/web": {"/web", "/web-wt/00001"}}}
	pass := r.Pass(t.Context())
	if pass.Err != nil {
		t.Fatal(pass.Err)
	}
	if got := fx.Calls(); !slices.Equal(got, []string{"reap 00001", "dispatch 00002"}) {
		t.Errorf("calls = %q, want 00001's web worktree reaped and 00002 dispatched", got)
	}

	// Without the worktree in web, 00001 is dispatched.
	fx.calls = nil
	r.Git = repoWorktrees{"/api": {"/api"}, "/web": {"/web"}, "/api-wt": {"/api-wt/00001"}}
	r.Pass(t.Context())
	if got := fx.Calls(); !slices.Contains(got, "dispatch 00001") {
		t.Errorf("calls = %q, want 00001 dispatched", got)
	}
}

func TestPassHooks(t *testing.T) {
	root := t.TempDir()
	writeJob(t, root, 1, ticket.Grading)
	writeJob(t, root, 2, ticket.Merging)
	fx := &fakeEffects{}
	grade, watch := &hook{detail: "grader g1"}, &hook{}
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: hctest.New(), Effects: fx, Git: worktrees{root},
		Grader: grade, Merger: watch}
	r.Pass(t.Context())
	if !slices.Equal(grade.calls, []ticket.ID{id(1)}) || !slices.Equal(watch.calls, []ticket.ID{id(2)}) {
		t.Errorf("grade %v merge %v", grade.calls, watch.calls)
	}
	// Only a hook that did something is logged.
	if got := detailsOf(t, root); !slices.Equal(got, []string{"00001 grade: grader g1"}) {
		t.Errorf("events = %q", got)
	}
}

func TestPassCoreDown(t *testing.T) {
	root := t.TempDir()
	writeJob(t, root, 1, ticket.Ready)
	core := hctest.New()
	core.Fail("terminal.list", errors.New("connection refused"))
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: core, Effects: fx, Git: worktrees{root}}
	p := r.Pass(t.Context())
	if p.Err == nil || !strings.Contains(p.Err.Error(), "connection refused") || len(fx.Calls()) != 0 {
		t.Errorf("pass = %+v, calls %q", p, fx.Calls())
	}
}

// project is a repository with jobs, a fake core and app wired like herdr, and well-behaved
// workers: each one asks to trust its folder and goes idle once trusted.
type project struct {
	root string
	cfg  config.Config
	core *hctest.Fake
	app  *apptest.Fake
}

var trustPrompt = &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission, Msg: "trust this folder"}

func newProject(t *testing.T, maxWorkers int) *project {
	t.Helper()
	root := testutil.GitRepo(t)
	p := &project{root: root, cfg: newConfig(root, maxWorkers), core: hctest.New(), app: apptest.New()}
	created, err := p.app.NewSpace(t.Context(), app.NewSpace{Name: "proj", Tab: "mgmt"})
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, "state/app.json", `{"space_id": "`+created.Space+`"}`)
	p.app.NewTerminal = func(folder string, _ []string) string {
		term, err := p.core.Run(context.Background(), hc.RunParams{Cwd: folder})
		if err != nil {
			panic(err)
		}
		return term.Address
	}
	p.core.After("terminal.run", func(c hctest.Call) {
		rp := c.Params.(hc.RunParams)
		if rp.Name == "" {
			return
		}
		term, err := p.core.Get(context.Background(), rp.Name)
		if err != nil {
			panic(err)
		}
		if tab := term.Label(app.LabelTab); tab != "" {
			if err := p.app.AddTerminal(tab, term.Address); err != nil {
				panic(err)
			}
		}
		if err := p.core.SetStatus(term.Address, trustPrompt); err != nil {
			panic(err)
		}
	})
	p.core.After("terminal.keys", func(c hctest.Call) {
		if err := p.core.SetStatus(c.Params.(hctest.KeysCall).Terminal, &hc.Status{State: hc.StatusIdle}); err != nil {
			panic(err)
		}
	})
	return p
}

// board is one board process's reconciler: a fresh one per "restart", sharing only the disk and
// the core, as a real restart does.
func (p *project) board() *reconcile.Reconciler {
	d := &dispatch.Dispatcher{Config: p.cfg, Core: p.core, App: p.app, Poll: time.Millisecond, BootTimeout: 2 * time.Second,
		ShowTimeout: 200 * time.Millisecond}
	return &reconcile.Reconciler{Config: p.cfg, Core: p.core, Git: gitx.Git{}, Effects: reconcile.Live{D: d}}
}

// workerRuns counts worker terminals started (the app's own tab terminals have no name).
func (p *project) workerRuns() int {
	n := 0
	for _, c := range p.core.CallsTo("terminal.run") {
		if c.(hc.RunParams).Name != "" {
			n++
		}
	}
	return n
}

func (p *project) worker(t *testing.T, serial int) string {
	t.Helper()
	f, err := job.Find(p.root, serial)
	if err != nil {
		t.Fatal(err)
	}
	return f.Worker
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

// cancelAfter wraps effects and cancels the pass's context once n actions have run: the board
// being killed between two actions.
type cancelAfter struct {
	reconcile.Effects
	n      int
	cancel context.CancelFunc
}

func (c *cancelAfter) Dispatch(ctx context.Context, id ticket.ID, resume bool) error {
	err := c.Effects.Dispatch(ctx, id, resume)
	if c.n--; c.n == 0 {
		c.cancel()
	}
	return err
}

func TestRestartTakesNoDuplicateActions(t *testing.T) {
	p := newProject(t, 2)
	writeJob(t, p.root, 1, ticket.Ready)
	writeTicket(t, p.root, 1, 1, ticket.Ready, `touches: ["a/**"]`)
	writeJob(t, p.root, 2, ticket.Ready)
	writeTicket(t, p.root, 2, 1, ticket.Ready, `touches: ["b/**"]`)
	writeJob(t, p.root, 3, ticket.Ready, `blocked_by: ["00001"]`)
	writeTicket(t, p.root, 3, 1, ticket.Ready)

	// Board 1 is killed after its first dispatch, mid-pass.
	ctx, cancel := context.WithCancel(t.Context())
	b1 := p.board()
	b1.Effects = &cancelAfter{Effects: b1.Effects, n: 1, cancel: cancel}
	if got := done(b1.Pass(ctx)); !slices.Equal(got, []string{"dispatch 00001"}) {
		t.Fatalf("board 1 did %q", got)
	}

	// Board 2 picks up where it stopped: only job 00002 is left to dispatch.
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"dispatch 00002"}) {
		t.Fatalf("board 2 did %q", got)
	}
	// Board 3 has nothing to do, and plans nothing.
	p3 := p.board().Pass(t.Context())
	if len(p3.Done) != 0 || len(p3.Next) != 0 {
		t.Fatalf("board 3 did %q, next %v", done(p3), p3.Next)
	}
	if p.workerRuns() != 2 {
		t.Fatalf("worker runs = %d, want 2", p.workerRuns())
	}

	// Job 00001's worker dies: one board redispatches it, and a restart doesn't do it again.
	first := p.worker(t, 1)
	if err := p.core.Finish(first, 1); err != nil {
		t.Fatal(err)
	}
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"redispatch 00001"}) {
		t.Fatalf("after death: %q", got)
	}
	second := p.worker(t, 1)
	if second == first || second == "" {
		t.Fatalf("worker after redispatch = %q (was %q)", second, first)
	}
	if got := done(p.board().Pass(t.Context())); len(got) != 0 {
		t.Fatalf("restart after redispatch did %q", got)
	}

	// It dies again: the next board (another restart) fails it rather than redispatching, because
	// the redispatch is in the event log, not in memory.
	if err := p.core.Finish(second, 1); err != nil {
		t.Fatal(err)
	}
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"fail 00001"}) {
		t.Fatalf("second death: %q", got)
	}
	if s := status(t, p.root, 1); s != ticket.Failed {
		t.Errorf("job 00001 is %s", s)
	}
	if got := done(p.board().Pass(t.Context())); len(got) != 0 {
		t.Fatalf("restart after fail did %q", got)
	}
	if p.workerRuns() != 3 {
		t.Errorf("worker runs = %d, want 3", p.workerRuns())
	}

	// Every job moved exactly once per step in the log.
	evs, _ := events.Read(p.root)
	var moves []string
	for _, e := range evs {
		moves = append(moves, fmt.Sprintf("%s %s>%s", e.Ticket, e.From, e.To))
	}
	want := []string{
		"00001 ready>in-progress", "00002 ready>in-progress",
		"00001 in-progress>in-progress", "00001 in-progress>failed",
	}
	if !slices.Equal(moves, want) {
		t.Errorf("event log = %q\nwant %q", moves, want)
	}
}

func TestRunPassesOnChanges(t *testing.T) {
	root := t.TempDir()
	writeJob(t, root, 1, ticket.Draft)
	fx := &fakeEffects{}
	core := hctest.New()
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: core, Effects: fx, Git: worktrees{root},
		Debounce: time.Millisecond, Resync: time.Hour}
	passes := make(chan reconcile.Pass, 100)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		r.Run(ctx, func(p reconcile.Pass) { passes <- p })
	}()
	defer func() { cancel(); <-stopped }()

	next := func(what string) reconcile.Pass {
		t.Helper()
		select {
		case p := <-passes:
			return p
		case <-time.After(5 * time.Second):
			t.Fatalf("no pass after %s", what)
			return reconcile.Pass{}
		}
	}
	if p := next("start"); len(p.Done) != 0 {
		t.Fatalf("first pass did %v", p.Done)
	}
	// A spec file changing triggers a pass.
	writeJob(t, root, 1, ticket.Ready)
	deadline := time.After(5 * time.Second)
	for !slices.Contains(fx.Calls(), "dispatch 00001") {
		select {
		case <-passes:
		case <-deadline:
			t.Fatal("feature made ready, but no pass dispatched it")
		}
	}
	// A core event triggers a pass too.
	for len(passes) > 0 {
		<-passes
	}
	if _, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{"rotor.project": "proj"}}); err != nil {
		t.Fatal(err)
	}
	next("core event")
}

func TestPassDispatchesJobs(t *testing.T) {
	root := t.TempDir()
	// Job 00001 is a draft: its ready ticket is not dispatched on its own. Job 00002 is ready
	// as a whole; job 00003's dead worker is replaced, and its failure to start is logged under it.
	writeJob(t, root, 1, ticket.Draft)
	writeTicket(t, root, 1, 1, ticket.Ready)
	writeJob(t, root, 2, ticket.Ready)
	writeTicket(t, root, 2, 1, ticket.Ready)
	writeJob(t, root, 3, ticket.InProgress, `worker: "w3"`)
	fx := &fakeEffects{fail: map[string]error{"redispatch 00003": errors.New("boom")}}
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: hctest.New(), Effects: fx, Git: worktrees{root}}

	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fx.Calls(); !slices.Equal(got, []string{"redispatch 00003", "dispatch 00002"}) {
		t.Errorf("calls = %q", got)
	}
	if got := detailsOf(t, root); !slices.Equal(got, []string{"00003 redispatch failed: boom"}) {
		t.Errorf("events = %q", got)
	}
}

// A ready job whose earlier worker left only things that can't hold work (an exited
// terminal, a clean worktree on a branch with no commits) is reaped and then dispatched, with no
// person involved. A restart between the two neither reaps nor dispatches twice.
func TestSafeLeftoversReapedThenDispatched(t *testing.T) {
	for _, tc := range []struct {
		name     string
		worktree bool
	}{
		{"exited worker, no worktree (00004)", false},
		{"exited worker and a clean, empty worktree", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProject(t, 3)
			writeJob(t, p.root, 1, ticket.Ready)
			writeTicket(t, p.root, 1, 1, ticket.Ready)
			old, err := p.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
				hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001"}})
			if err != nil {
				t.Fatal(err)
			}
			if err := p.core.Finish(old.Address, 1); err != nil {
				t.Fatal(err)
			}
			if tc.worktree {
				f, _ := job.Find(p.root, 1)
				plan := dispatch.JobPlanFor(p.cfg, f)
				testutil.Git(t, p.root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)
			}

			if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"reap 00001"}) {
				t.Fatalf("first pass did %q", got)
			}
			if _, err := p.core.Get(t.Context(), old.Address); err == nil {
				t.Errorf("exited worker %s not reaped", old.Address)
			}
			// A restart: the new board dispatches, and doesn't reap again.
			if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"dispatch 00001"}) {
				t.Fatalf("after restart: %q", got)
			}
			if got := done(p.board().Pass(t.Context())); len(got) != 0 {
				t.Fatalf("third pass did %q", got)
			}
			if p.workerRuns() != 1 {
				t.Errorf("worker runs = %d, want 1", p.workerRuns())
			}
			if s := status(t, p.root, 1); s != ticket.InProgress {
				t.Errorf("job 00001 is %s", s)
			}
		})
	}
}

// Leftovers that may hold work wait for a person, naming what makes them unsafe.
func TestUnsafeLeftoversWait(t *testing.T) {
	p := newProject(t, 3)
	writeJob(t, p.root, 1, ticket.Ready)
	writeTicket(t, p.root, 1, 1, ticket.Ready)
	f, _ := job.Find(p.root, 1)
	plan := dispatch.JobPlanFor(p.cfg, f)
	testutil.Git(t, p.root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)
	testutil.Git(t, plan.Worktree, "commit", "-q", "--allow-empty", "-m", "work")
	testutil.WriteFile(t, plan.Worktree, "wip.go", "package wip\n")

	pass := p.board().Pass(t.Context())
	if got := done(pass); len(got) != 0 {
		t.Fatalf("pass did %q", got)
	}
	if len(pass.Waiting) != 1 || pass.Waiting[0].Kind != reconcile.WaitLeftover ||
		pass.Waiting[0].Reason != "worktree has uncommitted changes: reap it (backed up), or fail and retry to resume" ||
		!slices.Equal(pass.Waiting[0].Unsafe, []string{"worktree has uncommitted changes", "branch has 1 commit"}) {
		t.Errorf("waiting = %+v", pass.Waiting)
	}
	if _, err := os.Stat(plan.Worktree); err != nil {
		t.Errorf("worktree: %v", err)
	}
}

// A branch with commits is work even when its worktree is gone (removed by hand, or a failed
// run sent back to ready): an exited worker beside it isn't reaped, since the reap deletes the
// branch.
func TestBranchWithCommitsNoWorktreeWaits(t *testing.T) {
	p := newProject(t, 3)
	writeJob(t, p.root, 1, ticket.Ready)
	writeTicket(t, p.root, 1, 1, ticket.Ready)
	f, _ := job.Find(p.root, 1)
	plan := dispatch.JobPlanFor(p.cfg, f)
	testutil.Git(t, p.root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)
	testutil.Git(t, plan.Worktree, "commit", "-q", "--allow-empty", "-m", "work")
	testutil.Git(t, p.root, "worktree", "remove", plan.Worktree)
	old, err := p.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.core.Finish(old.Address, 1); err != nil {
		t.Fatal(err)
	}

	pass := p.board().Pass(t.Context())
	if got := done(pass); len(got) != 0 {
		t.Fatalf("pass did %q", got)
	}
	if len(pass.Waiting) != 1 || pass.Waiting[0].Kind != reconcile.WaitLeftover ||
		pass.Waiting[0].Reason != "branch has 1 commit: reap it (backed up), or fail and retry to resume" {
		t.Errorf("waiting = %+v", pass.Waiting)
	}
	testutil.Git(t, p.root, "rev-parse", "--verify", "--quiet", "refs/heads/"+plan.Branch)

	// The board's D lists the same branch.
	left, err := reconcile.JobLeftovers(t.Context(), p.cfg, p.core, gitx.Git{}, f)
	if err != nil {
		t.Fatal(err)
	}
	if left.Branch != plan.Branch || left.Commits != 1 {
		t.Errorf("FeatureLeftovers = %+v", left)
	}
}

// A worktree root reached through a symlink (macOS's /tmp is one to /private/tmp) still finds
// the job's worktree, though git lists it by its resolved path.
func TestJobLeftoversSymlinkedWorktreeRoot(t *testing.T) {
	p := newProject(t, 3)
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "wt")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	p.cfg.WorktreeRoot = link
	writeJob(t, p.root, 1, ticket.InProgress)
	f, _ := job.Find(p.root, 1)
	plan := dispatch.JobPlanFor(p.cfg, f)
	testutil.Git(t, p.root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)

	left, err := reconcile.JobLeftovers(t.Context(), p.cfg, p.core, gitx.Git{}, f)
	if err != nil {
		t.Fatal(err)
	}
	if left.Worktree != plan.Worktree {
		t.Errorf("leftover worktree = %q, want %q", left.Worktree, plan.Worktree)
	}
}

// A review worktree under a worktree root reached through a symlink is still found as a leftover,
// and a pass reaps it with the done job.
func TestJobLeftoversReviewWorktreeSymlinkedRoot(t *testing.T) {
	p := newProject(t, 3)
	link := filepath.Join(t.TempDir(), "wt")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	p.cfg.WorktreeRoot = link
	writeJob(t, p.root, 1, ticket.Done)
	f, _ := job.Find(p.root, 1)
	review := dispatch.ReviewWorktree(p.cfg, 1, "security")
	testutil.Git(t, p.root, "worktree", "add", "-q", "--detach", review, "HEAD")

	left, err := reconcile.JobLeftovers(t.Context(), p.cfg, p.core, gitx.Git{}, f)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(left.Reviews, []string{review}) || !left.Blocks() {
		t.Fatalf("leftovers = %+v, want review worktree %s", left, review)
	}
	pass := p.board().Pass(t.Context())
	if got := done(pass); !slices.Equal(got, []string{"reap 00001"}) {
		t.Fatalf("pass did %q", got)
	}
	if _, err := os.Stat(review); !os.IsNotExist(err) {
		t.Errorf("review worktree left: %v", err)
	}
}

// pauseOnDispatch pauses rotor as its first dispatch runs: a pause landing mid-pass.
type pauseOnDispatch struct {
	*fakeEffects
	root   string
	paused bool
}

func (p *pauseOnDispatch) Dispatch(ctx context.Context, id ticket.ID, resume bool) error {
	if !p.paused {
		p.paused = true
		if _, err := action.Pause(p.root, "chris", time.Now()); err != nil {
			return err
		}
	}
	return p.fakeEffects.Dispatch(ctx, id, resume)
}

// A dispatch already running when the pause lands finishes; the pass starts no more. Progress
// hears of each action as it starts and ends.
func TestPassPausedMidPass(t *testing.T) {
	root := t.TempDir()
	writeJob(t, root, 1, ticket.Ready)
	writeJob(t, root, 2, ticket.Ready)
	fx := &fakeEffects{}
	var progress []string
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: hctest.New(), Effects: &pauseOnDispatch{fakeEffects: fx, root: root},
		Git: worktrees{root}, Progress: func(a reconcile.Action, running bool) {
			progress = append(progress, fmt.Sprintf("%s %v", a, running))
		}}
	p := r.Pass(t.Context())
	if got := fx.Calls(); !slices.Equal(got, []string{"dispatch 00001"}) {
		t.Errorf("calls = %q", got)
	}
	if want := []string{"dispatch 00001 true", "dispatch 00001 false"}; !slices.Equal(progress, want) {
		t.Errorf("progress = %q, want %q", progress, want)
	}
	// The pass after it sees the pause: both jobs wait as paused.
	var waits []string
	for _, w := range p.Waiting {
		waits = append(waits, string(w.Kind)+" "+w.ID.String())
	}
	if want := []string{"paused 00001", "paused 00002"}; !slices.Equal(waits, want) {
		t.Errorf("waiting = %q, want %q", waits, want)
	}

	if _, err := action.Resume(root, "chris", time.Now()); err != nil {
		t.Fatal(err)
	}
	fx.calls = nil
	r.Pass(t.Context())
	if got := fx.Calls(); !slices.Equal(got, []string{"dispatch 00001", "dispatch 00002"}) {
		t.Errorf("after resume: calls = %q", got)
	}
}

// Reaping a done job removes its PR snapshot: there is no PR left to show.
func TestLiveReapRemovesPRSnapshot(t *testing.T) {
	p := newProject(t, 1)
	writeJob(t, p.root, 1, ticket.Done)
	if _, err := merge.SavePRSnapshot(p.root, id(1), merge.PRSnapshot{URL: "https://github.com/o/r/pull/9", State: "MERGED"},
		time.Now()); err != nil {
		t.Fatal(err)
	}
	fx := p.board().Effects
	if _, err := fx.Reap(t.Context(), id(1)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := merge.LoadPRSnapshot(p.root, id(1)); ok || err != nil {
		t.Fatalf("snapshot left after reap: ok %v, %v", ok, err)
	}
}

// Observe diffs a merging job's branch against origin's default branch, deletions included, only
// when its repo has diff_holds on; a pass then dispatches a ready job its diff misses and logs the
// release.
func TestObserveDiffHolds(t *testing.T) {
	root := testutil.GitRepo(t)
	testutil.WriteFile(t, root, "keep.txt", "keep\n")
	testutil.Git(t, root, "add", "keep.txt")
	testutil.Git(t, root, "commit", "-q", "-m", "keep")
	withOrigin(t, root)
	for _, b := range []string{"rotor/00001-a", "rotor/00002-b"} {
		testutil.Git(t, root, "checkout", "-q", "-b", b, "main")
		testutil.WriteFile(t, root, "a.go", b+"\n")
		testutil.Git(t, root, "rm", "-q", "keep.txt")
		testutil.Git(t, root, "add", "a.go")
		testutil.Git(t, root, "commit", "-q", "-m", "work")
	}
	testutil.Git(t, root, "checkout", "-q", "main")
	head := testutil.Git(t, root, "rev-parse", "rotor/00001-a")
	writeJob(t, root, 1, ticket.Merging, "branch: rotor/00001-a")
	writeTicket(t, root, 1, 1, ticket.Done, `touches: ["a.go", "keep.txt", "docs/**"]`)
	writeJob(t, root, 2, ticket.Grading, "branch: rotor/00002-b")
	writeTicket(t, root, 2, 1, ticket.Done, `touches: ["a.go"]`)
	writeJob(t, root, 3, ticket.Ready)
	writeTicket(t, root, 3, 1, ticket.Ready, `touches: ["docs/x.md"]`)

	cfg := newConfig(root, 3)
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: cfg, Core: hctest.New(), Effects: fx, Git: gitx.Git{}}
	s, err := r.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if g := s.Git[id(1)]; g.Diffed || g.Changed != nil {
		t.Fatalf("diff_holds off: job 1's facts %+v, want no diff", g)
	}

	cfg.DiffHolds = true
	r.Config = cfg
	if s, err = r.Observe(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g := s.Git[id(1)]; !g.Diffed || g.Head != head || !slices.Equal(g.Changed, []string{"a.go", "keep.txt"}) {
		t.Fatalf("job 1's facts %+v, want a.go and keep.txt at %s", g, head)
	}
	if g := s.Git[id(2)]; g.Diffed {
		t.Fatalf("a grading job was diffed: %+v", g)
	}

	r.Pass(t.Context())
	if got := fx.Calls(); !slices.Equal(got, []string{"dispatch 00003"}) {
		t.Fatalf("calls %q, want dispatch 00003", got)
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(evs, func(e events.Event) bool {
		return e.Ticket == "00003" && e.Detail == "dispatch: released past 00001: its diff misses our touches"
	}) {
		t.Fatalf("no release logged: %+v", evs)
	}
}

// A merging job's diff reaching a released job's touches is logged once per head, across passes
// and a restart.
func TestCollisionLoggedOnce(t *testing.T) {
	root := testutil.GitRepo(t)
	withOrigin(t, root)
	testutil.Git(t, root, "checkout", "-q", "-b", "rotor/00001-a", "main")
	commit := func(name string) {
		testutil.WriteFile(t, root, name, name+"\n")
		testutil.Git(t, root, "add", name)
		testutil.Git(t, root, "commit", "-q", "-m", name)
	}
	commit("docs/x.md")
	testutil.Git(t, root, "checkout", "-q", "main")
	writeJob(t, root, 1, ticket.Merging, "branch: rotor/00001-a")
	writeTicket(t, root, 1, 1, ticket.Done, `touches: ["docs/**"]`)
	writeJob(t, root, 2, ticket.Grading)
	writeTicket(t, root, 2, 1, ticket.Done, `touches: ["docs/x.md"]`)
	cfg := newConfig(root, 3)
	cfg.DiffHolds = true
	board := func() *reconcile.Reconciler {
		return &reconcile.Reconciler{Config: cfg, Core: hctest.New(), Effects: &fakeEffects{}, Git: gitx.Git{}}
	}
	logged := func() int {
		evs, err := events.Read(root)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range evs {
			if e.Ticket == "00001" && strings.HasPrefix(e.Detail, "00001's diff now reaches 00002's touches: docs/x.md (head ") {
				n++
			}
		}
		return n
	}
	r := board()
	r.Pass(t.Context())
	r.Pass(t.Context())
	board().Pass(t.Context())
	if n := logged(); n != 1 {
		t.Fatalf("collision logged %d times, want once", n)
	}
	testutil.Git(t, root, "checkout", "-q", "rotor/00001-a")
	commit("docs/z.md")
	testutil.Git(t, root, "checkout", "-q", "main")
	board().Pass(t.Context())
	board().Pass(t.Context())
	if n := logged(); n != 2 {
		t.Fatalf("collision logged %d times after a new head, want twice", n)
	}
}

// withOrigin gives repo a bare origin with origin/HEAD set, and pushes a commit to origin's main
// from another clone, as a merged PR does. It returns origin's new tip.
func withOrigin(t *testing.T, repo string) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, repo, "clone", "-q", "--bare", repo, origin)
	testutil.Git(t, repo, "remote", "add", "origin", origin)
	testutil.Git(t, repo, "fetch", "-q", "origin")
	testutil.Git(t, repo, "remote", "set-head", "origin", "main")
	other := filepath.Join(t.TempDir(), "other")
	testutil.Git(t, repo, "clone", "-q", "-b", "main", origin, other)
	testutil.WriteFile(t, other, "merged.txt", "merged\n")
	testutil.Git(t, other, "add", "merged.txt")
	testutil.Git(t, other, "commit", "-q", "-m", "merged PR")
	testutil.Git(t, other, "push", "-q", "origin", "main")
	return testutil.Git(t, other, "rev-parse", "HEAD")
}

// Reaping a done job fast-forwards the main checkout's main to what merged; a second reap
// finds it up to date and says nothing about it.
func TestLiveReapFastForwardsMain(t *testing.T) {
	p := newProject(t, 1)
	tip := withOrigin(t, p.root)
	head := testutil.Git(t, p.root, "rev-parse", "HEAD")
	writeJob(t, p.root, 1, ticket.Done)
	fx := p.board().Effects

	detail, err := fx.Reap(t.Context(), id(1))
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, p.root, "rev-parse", "main"); got != tip {
		t.Fatalf("main at %s, want %s", got, tip)
	}
	if want := "main fast-forwarded " + head[:7] + " → " + tip[:7] + " (1 commit)"; detail != want {
		t.Fatalf("detail %q, want %q", detail, want)
	}
	if detail, err := fx.Reap(t.Context(), id(1)); err != nil || strings.Contains(detail, "fast-forward") {
		t.Fatalf("second reap = %q, %v; want no fast-forward", detail, err)
	}
}

// A dirty main checkout is left where it was; the reap still succeeds and says why.
func TestLiveReapDirtyMainSkipped(t *testing.T) {
	p := newProject(t, 1)
	withOrigin(t, p.root)
	testutil.WriteFile(t, p.root, "tracked.txt", "v1\n")
	testutil.Git(t, p.root, "add", "tracked.txt")
	head := testutil.Git(t, p.root, "rev-parse", "HEAD")
	writeJob(t, p.root, 1, ticket.Done)

	detail, err := p.board().Effects.Reap(t.Context(), id(1))
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, p.root, "rev-parse", "main"); got != head {
		t.Fatalf("dirty main moved to %s", got)
	}
	if want := "main not fast-forwarded, 1 behind origin/main: uncommitted changes in the main checkout"; detail != want {
		t.Fatalf("detail %q, want %q", detail, want)
	}
}

// A failed fetch is a warning in the detail, not a failed reap.
func TestLiveReapFetchFailsWarns(t *testing.T) {
	p := newProject(t, 1)
	testutil.Git(t, p.root, "remote", "add", "origin", filepath.Join(t.TempDir(), "gone.git"))
	writeJob(t, p.root, 1, ticket.Done)

	detail, err := p.board().Effects.Reap(t.Context(), id(1))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(detail, "warning: fast-forward main: ") {
		t.Fatalf("detail %q, want a fast-forward warning", detail)
	}
}

// A failing teardown goes into the reap's detail; the worktree and branch still go.
func TestLiveReapTeardownFailsNoted(t *testing.T) {
	p := newProject(t, 1)
	writeJob(t, p.root, 1, ticket.Done)
	p.cfg.Teardown = []string{"false"}
	f, err := job.Find(p.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	plan := dispatch.JobPlanFor(p.cfg, f)
	testutil.Git(t, p.root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)

	detail, err := p.board().Effects.Reap(t.Context(), id(1))
	if err != nil {
		t.Fatal(err)
	}
	want := "worktree " + filepath.Base(plan.Worktree) + ", branch " + plan.Branch + `, teardown failed: "false": exit status 1`
	if detail != want {
		t.Errorf("detail %q, want %q", detail, want)
	}
	if _, err := os.Stat(plan.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree kept after a failed teardown (%v)", err)
	}
}
