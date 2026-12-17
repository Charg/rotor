package grade_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// While the job's goal is held, grading still sends the job back, but parks its feedback rather
// than telling the live worker.
func TestJobGoalHeldParksFeedback(t *testing.T) {
	p := newJobProject(t, 3)
	testutil.WriteFile(t, p.data, "goals/port/goal.md",
		"---\nstatus: held\nhold: failures\ndone_when: x\nbudget:\n  total: 10\n---\n\n# port - P\n")
	spec := filepath.Join(p.data, "jobs/feat-00002/spec.md")
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec, []byte(strings.Replace(string(b), "\n---\n# Feature two", "\ngoal: port\n---\n# Feature two", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	p.answer(t, 1, revise)
	p.answer(t, 2, satisfied)
	p.answer(t, 3, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "in-progress 01:ready 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if sent := p.core.Sent(p.worker); len(sent) != 0 {
		t.Errorf("held goal's worker was told %q", sent)
	}
	got := moves(t, p.data)
	if last := got[len(got)-1]; !strings.HasSuffix(last, dispatch.ParkedDetail("port", "feedback")) {
		t.Errorf("last event = %q", last)
	}
	if saved, err := ticket.PendingFeedback(p.data, fid); err != nil || !strings.Contains(saved, "TestIt fails") {
		t.Errorf("parked feedback = %q, %v", saved, err)
	}
}
