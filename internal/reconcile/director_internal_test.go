package reconcile

import (
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/testutil"
)

// The budget warning is planned until it is logged, and once logged at a budget.total, never again
// at that total; raising the budget arms it again.
func TestGoalWarnOnce(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, "goals/port/goal.md", "---\nstatus: active\ndone_when: x\nbudget:\n  total: 100\n---\n\n# port - P\n")
	g, err := goal.Load(root, "port")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	planned := func() []Action {
		evs, err := events.Read(root)
		if err != nil {
			t.Fatal(err)
		}
		lf := director.FromLog(evs, nil, g, time.Time{}, nil)
		f := director.Facts{Slug: "port", Goal: g.Frontmatter, Spend: 85, Warned: lf.Warned, Ready: 5, Now: now,
			Last: director.LastTick{N: 1, State: director.TickRunning}}
		var d Decision
		State{Directors: []director.Facts{f}, Now: now}.planGoals(&d, false)
		return d.Actions
	}
	acts := planned()
	if len(acts) != 1 || acts[0].Kind != GoalWarn {
		t.Fatalf("actions = %v, want the warning", acts)
	}
	r := &Reconciler{Config: config.Config{Data: root}}
	if err := r.executeGoal(t.Context(), acts[0]); err != nil {
		t.Fatal(err)
	}
	if acts := planned(); len(acts) != 0 {
		t.Errorf("after the warning: actions = %v, want none", acts)
	}
	g.Budget.Total = 200
	if acts := planned(); len(acts) != 0 {
		t.Errorf("at $85 of $200: actions = %v, want none", acts)
	}
	g.Budget.Total = 101
	if acts := planned(); len(acts) != 1 || acts[0].Kind != GoalWarn {
		t.Errorf("budget raised to $101: actions = %v, want the warning again", acts)
	}
}

func TestNextGoalWake(t *testing.T) {
	now := time.Now()
	waits := []Wait{{Goal: "a", Until: now.Add(time.Minute)}, {Goal: "b", Until: now.Add(-time.Minute)}, {Goal: "c", Until: now.Add(30 * time.Second)}, {Goal: "d"}}
	if at, ok := nextGoalWake(waits, now); !ok || !at.Equal(now.Add(30*time.Second)) {
		t.Errorf("nextGoalWake = %v %v, want in 30s", at, ok)
	}
	if _, ok := nextGoalWake(nil, now); ok {
		t.Error("nextGoalWake of none is set")
	}
}
