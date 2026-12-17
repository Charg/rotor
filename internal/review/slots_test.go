package review_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/testutil"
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

// The job's own worktree keeps its slot through review: a reviewer takes the one dispatch left
// free beside it.
func TestStageReviewerBesideJobSlot(t *testing.T) {
	p := newProject(t, "correctness")
	p.cfg.Slots = config.Slots{Min: 1, Max: 2}
	if err := slot.Claim(p.data, slot.Record{Slot: 1, Worktree: "/wt/00002", Job: "00002"}); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	if got := p.slotRun("correctness"); got != "2" {
		t.Errorf("correctness ROTOR_SLOT = %q, want 2 (runs %v)", got, p.runs())
	}
}

// A waiting agent's retry keeps its retries and problem when it finally starts.
func TestStageWaitKeepsRetries(t *testing.T) {
	p := newProject(t, "correctness")
	p.cfg.Slots = config.Slots{Min: 1, Max: 1}
	if err := slot.Claim(p.data, slot.Record{Slot: 1, Worktree: "/elsewhere", Job: "00009"}); err != nil {
		t.Fatal(err)
	}
	waiting := review.Record{Round: 1, Retries: 1, Problem: "findings: not JSON", Waiting: "no free slot in 1..1"}
	testutil.WriteFile(t, p.data, "state/reviewers/00002-correctness.json", mustJSON(t, waiting))
	if d := p.step(t); d != "" || p.runs()["correctness"] != 0 {
		t.Fatalf("step = %q, runs %v", d, p.runs())
	}
	if err := slot.Release(p.data, 1); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	rec, err := review.LoadRecord(p.data, serial, "correctness")
	if err != nil || rec.State != review.Running || rec.Retries != 1 || rec.Problem != waiting.Problem || rec.Waiting != "" {
		t.Errorf("record = %+v, %v", rec, err)
	}
}

// A bricked reviewer whose replacement finds no free slot waits; once one frees, the replacement
// starts and is watched as one (limit.Replaced), named in the step's detail.
func TestStageReplacementWaitsForSlot(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	p := newProject(t, "correctness")
	marker := filepath.Join(t.TempDir(), "busy")
	p.cfg.Slots = config.Slots{Min: 1, Max: 1, Busy: "test -e " + marker}
	p.step(t)
	rec, err := review.LoadRecord(p.data, serial, "correctness")
	if err != nil || rec.Session == "" {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	transcript(t, rec.Session, "poisoned")
	term, err := p.core.Get(t.Context(), rec.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(limit.State{Resumed: []limit.Agent{{Terminal: rec.Terminal, Role: hc.RoleReviewer, Job: "00002",
		Subject: "correctness", Session: rec.Session, Turn: term.Turn}}})
	if err := os.MkdirAll(filepath.Dir(limit.Path(p.data)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(limit.Path(p.data), b, 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Dir(marker), "busy", "")
	p.answer(t, "correctness", "")

	if d := p.step(t); !strings.Contains(d, "reviewer correctness waits: no free slot in 1..1") {
		t.Fatalf("step = %q", d)
	}
	waiting, _ := review.LoadRecord(p.data, serial, "correctness")
	if waiting.Replaces != rec.Terminal || waiting.ReplacesSession != rec.Session || waiting.Terminal != "" {
		t.Fatalf("waiting record = %+v", waiting)
	}

	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if d := p.step(t); !strings.Contains(d, rec.Terminal+" (session "+rec.Session+") can't carry on after the usage limit; replaced by reviewer correctness") {
		t.Errorf("step = %q", d)
	}
	after, _ := review.LoadRecord(p.data, serial, "correctness")
	if after.State != review.Running || after.Terminal == "" || after.Terminal == rec.Terminal {
		t.Fatalf("record = %+v", after)
	}
	l, err := limit.Read(p.data)
	if err != nil || len(l.Resumed) != 1 || l.Resumed[0].Terminal != after.Terminal || !l.Resumed[0].Replaced {
		t.Errorf("hold = %+v, %v", l, err)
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
