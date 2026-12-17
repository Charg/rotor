package review_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// While the job's goal is held, a send-back still moves the job back to in-progress, but its
// findings are parked for when the goal is active again: the live, idle worker is told nothing.
func TestStageChangesRequestedGoalHeld(t *testing.T) {
	p := newProject(t, "correctness")
	testutil.WriteFile(t, p.data, "goals/port/goal.md",
		"---\nstatus: held\nhold: budget\ndone_when: x\nbudget:\n  total: 10\n---\n\n# port - P\n")
	spec := filepath.Join(p.data, "jobs/feat-00002/spec.md")
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec, []byte(strings.Replace(string(b), "\n---\n# Feature two", "\ngoal: port\n---\n# Feature two", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	p.changesRequested(t)
	if got := p.status(t); got != ticket.InProgress {
		t.Fatalf("status = %s", got)
	}
	if sent := p.core.Sent(p.worker); len(sent) != 0 {
		t.Errorf("held goal's worker was told %q", sent)
	}
	if names, _ := inbox.Pending(inbox.Dir(p.data, 2)); len(names) != 0 {
		t.Errorf("findings queued in the inbox: %v", names)
	}
	saved, err := ticket.PendingFeedback(p.data, jid)
	if err != nil || !strings.Contains(saved, "F1: Off by one") {
		t.Errorf("parked feedback = %q, %v", saved, err)
	}
	if e := p.lastEvent(t); !strings.Contains(e.Detail, dispatch.ParkedDetail("port", "findings")) {
		t.Errorf("last event = %+v", e)
	}
}
