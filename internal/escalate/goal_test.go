package escalate_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func writeGoal(t *testing.T, root, slug, fm string) {
	t.Helper()
	testutil.WriteFile(t, root, "goals/"+slug+"/goal.md", "---\n"+fm+"done_when: x\nbudget:\n  total: 100\n---\n# "+slug+" - G\n")
}

func goalEvent(t *testing.T, root string, e events.Event) {
	t.Helper()
	if err := events.Append(root, e); err != nil {
		t.Fatal(err)
	}
}

func goalLines(t *testing.T, root string) []string {
	t.Helper()
	goals, _, err := goal.List(root)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	measures := map[string][]goal.Point{}
	for _, g := range goals {
		if measures[g.Slug], err = goal.Measures(root, g.Slug); err != nil {
			t.Fatal(err)
		}
	}
	var out []string
	for _, e := range escalate.DetectGoals(goals, evs, measures) {
		out = append(out, e.Line())
	}
	return out
}

// Each hold but paused escalates with its reason; so do a confirm, a budget warning and a measure
// that gave no number twice at one head.
func TestDetectGoals(t *testing.T) {
	for _, h := range goal.Holds {
		t.Run(string(h), func(t *testing.T) {
			root := t.TempDir()
			writeGoal(t, root, "port", "status: held\nhold: "+string(h)+"\n")
			goalEvent(t, root, events.Event{TS: t0, Ticket: goal.EventKey("port"), From: "active", To: "held", Actor: "rotor",
				Detail: "hold: " + string(h) + "; why it stopped"})
			got := goalLines(t, root)
			if h == goal.HoldPaused {
				if len(got) != 0 {
					t.Errorf("paused: %q, want nothing", got)
				}
				return
			}
			want := "rotor: goal-" + string(h) + " port why it stopped - see rotor goal status port"
			if !slices.Equal(got, []string{want}) {
				t.Errorf("lines = %q, want %q", got, want)
			}
		})
	}
	t.Run("confirm", func(t *testing.T) {
		root := t.TempDir()
		writeGoal(t, root, "port", "status: confirm\n")
		want := "rotor: goal-confirm port - a person accepts it with rotor goal accept port - see rotor goal status port"
		if got := goalLines(t, root); !slices.Equal(got, []string{want}) {
			t.Errorf("lines = %q, want %q", got, want)
		}
	})
	t.Run("budget warning", func(t *testing.T) {
		root := t.TempDir()
		writeGoal(t, root, "port", "status: active\n")
		goalEvent(t, root, events.Event{TS: t0, Ticket: goal.EventKey("port"), Actor: "rotor", Detail: director.WarnDetail(81, 100)})
		want := "rotor: goal-budget-warn port spent $81.00 of $100.00 - see rotor goal status port"
		if got := goalLines(t, root); !slices.Equal(got, []string{want}) {
			t.Errorf("lines = %q, want %q", got, want)
		}
		writeGoal(t, root, "port", "status: done\n")
		if got := goalLines(t, root); len(got) != 0 {
			t.Errorf("done goal: %q", got)
		}
	})
	t.Run("measure broken", func(t *testing.T) {
		root := t.TempDir()
		writeGoal(t, root, "port", "status: active\n")
		for _, p := range []goal.Point{{TS: t0, Head: "abcdef123", Err: "crash"}, {TS: t0.Add(time.Minute), Head: "abcdef123", Err: "timed out"}} {
			if err := goal.AppendMeasure(root, "port", p); err != nil {
				t.Fatal(err)
			}
		}
		want := "rotor: goal-measure-broken port no number twice at abcdef1: timed out - see rotor goal status port"
		if got := goalLines(t, root); !slices.Equal(got, []string{want}) {
			t.Errorf("lines = %q, want %q", got, want)
		}
		// A number after: nothing.
		if err := goal.AppendMeasure(root, "port", goal.Point{TS: t0.Add(2 * time.Minute), Head: "abcdef123", Passing: 1, Total: 2}); err != nil {
			t.Fatal(err)
		}
		if got := goalLines(t, root); len(got) != 0 {
			t.Errorf("after a number: %q", got)
		}
	})
	t.Run("errs at different heads", func(t *testing.T) {
		root := t.TempDir()
		writeGoal(t, root, "port", "status: active\n")
		for _, p := range []goal.Point{{TS: t0, Head: "a", Err: "crash"}, {TS: t0.Add(time.Minute), Head: "b", Err: "crash"}} {
			if err := goal.AppendMeasure(root, "port", p); err != nil {
				t.Fatal(err)
			}
		}
		if got := goalLines(t, root); len(got) != 0 {
			t.Errorf("lines = %q, want none", got)
		}
	})
}

// A goal escalation reaches mgmt once, a restarted relay doesn't repeat it, and one whose goal
// was resumed before delivery is dropped. Its delivery is logged on the goal's event key.
func TestGoalEscalationOnceAcrossRestarts(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	writeGoal(t, e.root, "port", "status: held\nhold: failures\n")
	goalEvent(t, e.root, events.Event{TS: t0, Ticket: goal.EventKey("port"), From: "active", To: "held", Actor: string(ticket.Rotor),
		Detail: "hold: failures; 3 goal jobs failed in a row"})
	e.run(t)
	for range 3 {
		restarted := &escalate.Relay{Data: e.root, Project: "proj", Core: e.core}
		if res := restarted.Run(t.Context()); len(res) != 0 {
			t.Errorf("results after restart %+v", res)
		}
	}
	if got := e.core.Sent(addr); len(got) != 1 || got[0] != "rotor: goal-failures port 3 goal jobs failed in a row - see rotor goal status port" {
		t.Fatalf("sent %q", got)
	}
	evs, err := events.Read(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if last := evs[len(evs)-1]; last.Ticket != goal.EventKey("port") {
		t.Errorf("delivery logged as %+v, want on the goal's key", last)
	}

	// Held again while mgmt is busy, then resumed before it is delivered: dropped.
	e.status(t, addr, hc.StatusWorking)
	goalEvent(t, e.root, events.Event{TS: t0.Add(time.Hour), Ticket: goal.EventKey("port"), From: "active", To: "held", Actor: string(ticket.Rotor),
		Detail: "hold: failures; again"})
	e.run(t)
	if got := e.pending(t); !slices.Equal(got, []string{"goal-failures port"}) {
		t.Fatalf("pending = %q", got)
	}
	writeGoal(t, e.root, "port", "status: active\n")
	e.run(t)
	if got := e.pending(t); len(got) != 0 {
		t.Errorf("pending after the resume = %q", got)
	}
}

// A goal whose measure history is torn gives an error result, but job escalations still reach mgmt
// and the goal's queued escalation is kept, not dropped as no longer applying.
func TestGoalMeasuresUnreadable(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	writeGoal(t, e.root, "port", "status: held\nhold: failures\n")
	goalEvent(t, e.root, events.Event{TS: t0, Ticket: goal.EventKey("port"), From: "active", To: "held", Actor: string(ticket.Rotor),
		Detail: "hold: failures; 3 goal jobs failed in a row"})
	e.run(t)
	if err := os.MkdirAll(filepath.Dir(goal.MeasureFile(e.root, "port")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goal.MeasureFile(e.root, "port"), []byte("{torn"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.fail(t, 1, t0.Add(time.Minute))
	e.status(t, addr, hc.StatusIdle)
	res := e.relay.Run(t.Context())
	var errs int
	for _, r := range res {
		if r.Err != nil {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("results = %+v, want one error for port", res)
	}
	if got := e.core.Sent(addr); len(got) != 1 || !strings.HasPrefix(got[0], "rotor: goal-failures port") {
		t.Errorf("sent %q, want the queued goal escalation first", got)
	}
	e.status(t, addr, hc.StatusIdle)
	e.relay.Run(t.Context())
	if got := e.core.Sent(addr); len(got) != 2 || !strings.HasPrefix(got[1], "rotor: failed 00001") {
		t.Errorf("sent %q, want the job escalation next", got)
	}
}
