package review_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/slot"
)

// slotRun is the slot reviewer name's last start saw, "" when it had none.
func (p *rproject) slotRun(name string) string {
	slotOf := ""
	for _, c := range p.core.CallsTo("terminal.run") {
		if rp := c.(hc.RunParams); rp.Labels[hc.LabelReviewer] == name {
			slotOf = rp.Env[dispatch.EnvSlot]
		}
	}
	return slotOf
}

// With every slot taken a reviewer isn't started: its record carries the wait, written once over
// several steps, and it starts once a slot frees. Nothing fails and no retry is spent.
func TestStageWaitsForSlot(t *testing.T) {
	p := newProject(t, "correctness", "tests")
	p.cfg.Slots = config.Slots{Min: 1, Max: 1}

	detail := p.step(t)
	if got := p.names(t); len(got) != 1 || got[0] != "correctness" {
		t.Fatalf("agents = %v, want correctness alone", got)
	}
	if got := p.slotRun("correctness"); got != "1" {
		t.Errorf("correctness ROTOR_SLOT = %q, want 1", got)
	}
	if !strings.Contains(detail, "reviewer tests waits: no free slot in 1..1") {
		t.Errorf("detail = %q", detail)
	}
	path := review.RecordPath(p.data, serial, "tests")
	rec, err := review.LoadRecord(p.data, serial, "tests")
	if err != nil || rec != (review.Record{Round: 1, Waiting: "no free slot in 1..1"}) {
		t.Fatalf("tests' record = %+v, %v", rec, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	for range 3 {
		if d := p.step(t); d != "" {
			t.Errorf("waiting step = %q, want nothing", d)
		}
	}
	if again, err := os.Stat(path); err != nil || !again.ModTime().Equal(st.ModTime()) {
		t.Errorf("tests' record rewritten while waiting (%v)", err)
	}
	if p.runs()["tests"] != 0 {
		t.Errorf("tests started: %v", p.runs())
	}

	// correctness reports: its worktree goes, its slot with it, and tests starts in it.
	p.answer(t, "correctness", noFindings)
	p.step(t)
	if got := p.slotRun("tests"); got != "1" {
		t.Errorf("tests ROTOR_SLOT = %q, want 1 (runs %v)", got, p.runs())
	}
	rec, err = review.LoadRecord(p.data, serial, "tests")
	if err != nil || rec.State != review.Running || rec.Waiting != "" || rec.Retries != 0 {
		t.Errorf("tests' record = %+v, %v", rec, err)
	}
	recs, err := slot.List(p.data)
	if err != nil || len(recs) != 1 || recs[0].Worktree != dispatch.ReviewWorktree(p.cfg, serial, "tests") {
		t.Errorf("slots = %+v, %v", recs, err)
	}
	if s := p.status(t); s != "review" {
		t.Errorf("status = %s", s)
	}
}

// Without [slots] review starts every reviewer and gives none ROTOR_SLOT.
func TestStageWithoutSlots(t *testing.T) {
	p := newProject(t, "correctness", "tests")
	p.step(t)
	if got := p.names(t); len(got) != 2 {
		t.Fatalf("agents = %v", got)
	}
	for _, c := range p.core.CallsTo("terminal.run") {
		if _, ok := c.(hc.RunParams).Env[dispatch.EnvSlot]; ok {
			t.Errorf("an agent got ROTOR_SLOT: %+v", c)
		}
	}
	if recs, _ := slot.List(p.data); len(recs) != 0 {
		t.Errorf("slot records: %+v", recs)
	}
}
