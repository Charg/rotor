package reconcile_test

import (
	"slices"
	"testing"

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
