package reconcile_test

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/limit"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"

	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// writeGoal writes goal slug's goal.md in status with optional extra frontmatter lines.
func writeGoal(t *testing.T, root, slug, status string, extra ...string) {
	t.Helper()
	fm := "status: " + status + "\ndone_when: \"it works\"\nbudget:\n  total: 100\n"
	for _, e := range extra {
		fm += e + "\n"
	}
	testutil.WriteFile(t, root, "goals/"+slug+"/goal.md", "---\n"+fm+"---\n\n# "+slug+" - G\n")
}

// A pass reads the goals: each running goal keeps to its share of max_workers beside ad-hoc jobs,
// and a held goal's ready jobs wait. Of two workers by weights port 2, docs 1 and ad hoc 1, port
// gets one and ad hoc the other (a tie with docs goes to ad hoc); held docs is owed nothing.
func TestPassGoalShares(t *testing.T) {
	root := t.TempDir()
	writeGoal(t, root, "port", "active", "weight: 2")
	writeGoal(t, root, "docs", "held", "hold: budget")
	writeGoal(t, root, "old", "done")
	writeJob(t, root, 1, ticket.Ready, "goal: docs")
	writeJob(t, root, 2, ticket.Ready, "goal: port")
	writeJob(t, root, 3, ticket.Ready, "goal: port")
	writeJob(t, root, 4, ticket.Ready, "goal: old")
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: newConfig(root, 2), Core: hctest.New(), Effects: fx, Git: worktrees{root}}
	s, err := r.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d := reconcile.Decide(s)
	var dispatched []string
	for _, a := range d.Actions {
		dispatched = append(dispatched, a.String())
	}
	// A done goal's job (4) counts as ad hoc, which has a share of one.
	if want := []string{"dispatch 00002", "dispatch 00004"}; !slices.Equal(dispatched, want) {
		t.Errorf("actions = %q, want %q", dispatched, want)
	}
	var waits []string
	for _, w := range d.Waiting {
		waits = append(waits, string(w.Kind)+" "+w.String())
	}
	want := []string{
		"goal 00001 goal docs held: budget",
		"share 00003 goal port at its share (1 of 2 workers); 1 free slot owed to other goals",
	}
	if !slices.Equal(waits, want) {
		t.Errorf("waits = %q, want %q", waits, want)
	}
}

// A send-back parked while the goal was held reaches the live worker once the goal is active
// again, once; while it is held the worker is told nothing.
func TestPassDeliversParkedFeedback(t *testing.T) {
	root := t.TempDir()
	core := hctest.New()
	term, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	writeGoal(t, root, "port", "held", "hold: paused")
	writeJob(t, root, 1, ticket.InProgress, "goal: port", "worker: "+term.Address)
	if err := ticket.SaveFeedback(root, id(1), "rotor: fix it"); err != nil {
		t.Fatal(err)
	}
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: newConfig(root, 2), Core: core, Effects: fx, Git: worktrees{root}}

	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if sent := core.Sent(term.Address); len(sent) != 0 {
		t.Errorf("held goal's worker was told %q", sent)
	}
	if fb, _ := ticket.PendingFeedback(root, id(1)); fb != "rotor: fix it" {
		t.Errorf("parked feedback = %q", fb)
	}

	writeGoal(t, root, "port", "active")
	for range 2 {
		if p := r.Pass(t.Context()); p.Err != nil {
			t.Fatal(p.Err)
		}
	}
	if sent := core.Sent(term.Address); !slices.Equal(sent, []string{"rotor: fix it"}) {
		t.Errorf("worker was told %q, want the parked feedback once", sent)
	}
	if fb, _ := ticket.PendingFeedback(root, id(1)); fb != "" {
		t.Errorf("feedback still parked: %q", fb)
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(evs, func(e events.Event) bool {
		return strings.Contains(e.Detail, reconcile.ParkedDeliveredDetail("port", term.Address))
	}) {
		t.Errorf("no delivery event in %v", evs)
	}
	if got := fx.Calls(); len(got) != 0 {
		t.Errorf("calls = %q, want none", got)
	}
}

// A held goal's job whose worker died waits for the goal; once it is active again the new
// worker is started, and gets the parked feedback in its first prompt (dispatch).
func TestPassHeldGoalDeadWorkerWaits(t *testing.T) {
	root := t.TempDir()
	writeGoal(t, root, "port", "held", "hold: budget")
	writeJob(t, root, 1, ticket.InProgress, "goal: port", "worker: gone1")
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: newConfig(root, 2), Core: hctest.New(), Effects: fx, Git: worktrees{root}}
	p := r.Pass(t.Context())
	if p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fx.Calls(); len(got) != 0 {
		t.Errorf("calls = %q, want none while held", got)
	}
	if len(p.Waiting) != 1 || p.Waiting[0].Kind != reconcile.WaitGoal {
		t.Errorf("waiting = %+v", p.Waiting)
	}
	writeGoal(t, root, "port", "active")
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fx.Calls(); !slices.Equal(got, []string{"redispatch 00001"}) {
		t.Errorf("calls = %q, want the redispatch", got)
	}
}

// parkedJob is a project with job 00001 of goal port, held, in progress with a live idle worker
// and parked feedback.
func parkedJob(t *testing.T) (root string, core *hctest.Fake, worker string, r *reconcile.Reconciler) {
	t.Helper()
	root = t.TempDir()
	core = hctest.New()
	term, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	writeGoal(t, root, "port", "held", "hold: paused")
	writeJob(t, root, 1, ticket.InProgress, "goal: port", "worker: "+term.Address)
	if err := ticket.SaveFeedback(root, id(1), "rotor: fix it"); err != nil {
		t.Fatal(err)
	}
	r = &reconcile.Reconciler{Config: newConfig(root, 2), Core: core, Effects: &fakeEffects{}, Git: worktrees{root}}
	return root, core, term.Address, r
}

// A goal abandoned while held no longer shares max_workers, but its job's parked feedback still
// reaches the live worker.
func TestPassDeliversParkedFeedbackAfterAbandon(t *testing.T) {
	root, core, worker, r := parkedJob(t)
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	writeGoal(t, root, "port", "abandoned")
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if sent := core.Sent(worker); !slices.Equal(sent, []string{"rotor: fix it"}) {
		t.Errorf("worker was told %q, want the parked feedback", sent)
	}
	if fb, _ := ticket.PendingFeedback(root, id(1)); fb != "" {
		t.Errorf("feedback still parked: %q", fb)
	}
}

// While the account hold holds, parked feedback waits; once it lifts it is told.
func TestPassParkedFeedbackWaitsForAccountHold(t *testing.T) {
	root, core, worker, r := parkedJob(t)
	writeGoal(t, root, "port", "active")
	start := time.Now()
	if _, err := limit.Raise(root, cost.Refused{Kind: cost.RefusalLimit}, limit.Agent{Terminal: "other", Role: hc.RoleGrader},
		limit.Backoff{Limit: time.Hour}, start); err != nil {
		t.Fatal(err)
	}
	r.Now = func() time.Time { return start.Add(time.Minute) }
	r.Pass(t.Context())
	if sent := core.Sent(worker); len(sent) != 0 {
		t.Errorf("told %q under the account hold", sent)
	}
	r.Now = func() time.Time { return start.Add(2 * time.Hour) }
	r.Pass(t.Context())
	if sent := core.Sent(worker); !slices.Equal(sent, []string{"rotor: fix it"}) {
		t.Errorf("worker was told %q after the hold, want the parked feedback", sent)
	}
}

// A restart after the send but before the clear: the mark names the worker, so the feedback is
// cleared without telling it again. A mark for another terminal is a dispatch's: left alone.
func TestPassParkedFeedbackRestart(t *testing.T) {
	root, core, worker, r := parkedJob(t)
	writeGoal(t, root, "port", "active")
	path := ticket.FeedbackPath(root, id(1))
	if err := ticket.MarkSending(path, "t-new"); err != nil {
		t.Fatal(err)
	}
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if fb, _ := ticket.PendingFeedback(root, id(1)); fb != "rotor: fix it" || len(core.Sent(worker)) != 0 {
		t.Errorf("another terminal's mark: feedback %q, sent %q", fb, core.Sent(worker))
	}
	if err := ticket.UnmarkSending(path); err != nil {
		t.Fatal(err)
	}
	if err := ticket.MarkSending(path, worker); err != nil {
		t.Fatal(err)
	}
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if fb, _ := ticket.PendingFeedback(root, id(1)); fb != "" || len(core.Sent(worker)) != 0 {
		t.Errorf("own mark: feedback %q, sent %q; want cleared, nothing sent again", fb, core.Sent(worker))
	}
}

// Observe fills each running goal's live spend: its jobs' sessions and its ticks', a running one
// read again once it grew. A draft goal gets none.
func TestObserveGoalSpend(t *testing.T) {
	root, claude := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	opus, err := os.ReadFile("../cost/testdata/opus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, claude, "projects/-wt/w1.jsonl", string(opus))
	testutil.WriteFile(t, claude, "projects/-wt/t1.jsonl", string(opus))
	writeGoal(t, root, "port", "active")
	writeGoal(t, root, "idea", "draft")
	writeJob(t, root, 1, ticket.InProgress, "goal: port")
	for _, ev := range []events.Event{
		{Ticket: "00001", From: "ready", To: "in-progress", Detail: "worker t1, session w1"},
		{Ticket: "goal:port", Detail: "director tick 1 t2, session t1"},
	} {
		if err := events.Append(root, ev); err != nil {
			t.Fatal(err)
		}
	}
	clock := time.Now()
	r := &reconcile.Reconciler{Config: newConfig(root, 2), Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{root},
		Now: func() time.Time { return clock }}
	s, err := r.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const one = 0.02186 // opus.jsonl
	sp := s.Goals.Spend["port"]
	if math.Abs(sp.Dollars()-2*one) > 1e-9 || sp.Jobs.Sessions != 1 || sp.Ticks.Sessions != 1 {
		t.Fatalf("port's spend = %+v, want $%v over a job's and a tick's session", sp, 2*one)
	}
	if _, ok := s.Goals.Spend["idea"]; ok {
		t.Errorf("a draft goal has a spend: %+v", s.Goals.Spend)
	}
	f, err := os.OpenFile(filepath.Join(claude, "projects/-wt/w1.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"assistant","message":{"id":"msg_9","model":"claude-opus-5-5","usage":{"output_tokens":1000}}}
`)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(claude, "projects/-wt/w1.jsonl"), later, later); err != nil {
		t.Fatal(err)
	}
	// A pass within cost.SpendFresh keeps the summary it has; a later one reads the growth.
	if s, err = r.Observe(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.Goals.Spend["port"].Dollars(); math.Abs(got-2*one) > 1e-9 {
		t.Errorf("within SpendFresh: $%v, want the summary's $%v", got, 2*one)
	}
	clock = clock.Add(cost.SpendFresh)
	if s, err = r.Observe(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.Goals.Spend["port"].Dollars(); math.Abs(got-(2*one+0.02)) > 1e-9 {
		t.Errorf("after the worker spent more: $%v, want $%v", got, 2*one+0.02)
	}

	// A digest that doesn't parse makes the goal's spend unreadable, not the pass.
	testutil.WriteFile(t, r.Config.Data, strings.TrimPrefix(cost.DigestPath(r.Config.Data, 1), r.Config.Data+"/"), "{not json")
	if s, err = r.Observe(t.Context()); err != nil {
		t.Fatalf("a bad digest failed the pass: %v", err)
	}
	if _, ok := s.Goals.Spend["port"]; ok || s.Goals.SpendErr["port"] == "" {
		t.Errorf("spend = %+v, errors = %v; want port's error", s.Goals.Spend, s.Goals.SpendErr)
	}
}
