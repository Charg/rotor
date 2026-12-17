package merge_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// holdGoal makes job 00001 a job of goal port and holds the goal.
func holdGoal(t *testing.T, data string) {
	t.Helper()
	testutil.WriteFile(t, data, "goals/port/goal.md",
		"---\nstatus: held\nhold: budget\ndone_when: x\nbudget:\n  total: 10\n---\n\n# port - P\n")
	spec := filepath.Join(data, "jobs/feat-00001/spec.md")
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec, []byte(strings.Replace(string(b), "---\n", "---\ngoal: port\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Failing checks send a held goal's job back, but the feedback is parked: the live worker is told
// nothing.
func TestChecksBounceGoalHeldParks(t *testing.T) {
	p := newChecksProject(t, 0)
	holdGoal(t, p.cfg.Data)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	if s := status(t, p.cfg.Data).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
	if sent := p.core.Sent(p.worker); len(sent) != 0 {
		t.Errorf("held goal's worker was told %q", sent)
	}
	if fb, _ := ticket.PendingFeedback(p.cfg.Data, id1); !strings.Contains(fb, "FAIL: TestThing") {
		t.Errorf("parked feedback %q", fb)
	}
	if ev := lastEvent(t, p.cfg.Data); !strings.Contains(ev.Detail, dispatch.ParkedDetail("port", "feedback")) {
		t.Errorf("event %+v", ev)
	}
}

// A conflict sends a held goal's job back (prBounce) with its feedback parked.
func TestConflictGoalHeldParks(t *testing.T) {
	p := newChecksProject(t, 0)
	holdGoal(t, p.cfg.Data)
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	p.watch(t)
	if s := status(t, p.cfg.Data).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
	if sent := p.core.Sent(p.worker); len(sent) != 0 {
		t.Errorf("held goal's worker was told %q", sent)
	}
	if fb, _ := ticket.PendingFeedback(p.cfg.Data, id1); !strings.Contains(fb, "conflicts with main") {
		t.Errorf("parked feedback %q", fb)
	}
	if ev := lastEvent(t, p.cfg.Data); !strings.Contains(ev.Detail, dispatch.ParkedDetail("port", "feedback")) {
		t.Errorf("event %+v", ev)
	}
}
