package reconcile_test

import (
	"slices"
	"strings"
	"testing"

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
	r.Pass(t.Context())
	if got := fx.Calls(); !slices.Equal(got, []string{"redispatch 00001"}) {
		t.Errorf("calls = %q, want the redispatch", got)
	}
}
