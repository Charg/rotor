package grade_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/ticket"
)

// roundVerdict reads the verdict id was given in round from its round file.
func (p *fproject) roundVerdict(t *testing.T, id ticket.ID, round int) grade.Verdict {
	t.Helper()
	b, err := os.ReadFile(grade.RoundVerdictPath(p.root, id, round))
	if err != nil {
		t.Fatal(err)
	}
	var v grade.Verdict // an unusable round's failed verdict has no criteria, so not ParseVerdict
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("round %d of %s: %v", round, id, err)
	}
	return v
}

// noRoundVerdict fails when id has a round file for round.
func (p *fproject) noRoundVerdict(t *testing.T, id ticket.ID, round int) {
	t.Helper()
	if _, err := os.Stat(grade.RoundVerdictPath(p.root, id, round)); !os.IsNotExist(err) {
		t.Errorf("round %d of %s has a round file: %v", round, id, err)
	}
}

func TestRoundVerdictPath(t *testing.T) {
	if got, want := grade.RoundVerdictPath("/r", ftid(3), 2), "/r/.rotor/rounds/00002-03.r2.json"; got != want {
		t.Errorf("ticket: %q, want %q", got, want)
	}
	if got, want := grade.RoundVerdictPath("/r", fid, 11), "/r/.rotor/rounds/00002.r11.json"; got != want {
		t.Errorf("job: %q, want %q", got, want)
	}
}

func TestRoundsKeepEveryVerdict(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, satisfied)
	p.answer(t, 2, revise)
	p.answer(t, 3, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "in-progress 01:done 02:ready 03:done" {
		t.Fatalf("after round 1: %s", got)
	}

	p.redo(t, 2)
	p.submit(t)
	p.step(t)
	p.gate(t, verifyPassed)
	p.step(t)
	p.answer(t, 2, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "merging 01:done 02:done 03:done" {
		t.Fatalf("after round 2: %s", got)
	}

	r1 := p.roundVerdict(t, ftid(2), 1)
	if r1.Verdict != grade.NeedsRevision || r1.Met() != 0 || len(r1.Criteria) != 1 || r1.Criteria[0].Evidence != "TestIt fails" ||
		!strings.Contains(r1.Feedback, "want 2, got 3") {
		t.Errorf("02's round 1 = %+v, want the needs_revision verdict", r1)
	}
	if r2 := p.roundVerdict(t, ftid(2), 2); r2.Verdict != grade.Satisfied || r2.Met() != 1 {
		t.Errorf("02's round 2 = %+v, want satisfied", r2)
	}
	for _, n := range []int{1, 3} {
		if v := p.roundVerdict(t, ftid(n), 1); v.Verdict != grade.Satisfied {
			t.Errorf("%s's round 1 = %+v", ftid(n), v)
		}
		// Kept by Regrade in round 2: no new verdict, so no round file.
		p.noRoundVerdict(t, ftid(n), 2)
	}
	// Round 1 ran no verify gate; round 2's gate verdict is the job's.
	p.noRoundVerdict(t, fid, 1)
	if v := p.roundVerdict(t, fid, 2); v.Verdict != grade.Satisfied || !strings.Contains(v.Criteria[0].Text, "just test") {
		t.Errorf("gate's round 2 = %+v", v)
	}
	// The live verdict file is the last grader's, as before.
	if v, err := grade.ReadVerdict(p.root, ftid(2)); err != nil || v.Verdict != grade.Satisfied {
		t.Errorf("live verdict = %+v, %v", v, err)
	}
}

func TestRoundsWholeUnit(t *testing.T) {
	p := newBugProject(t, 3, false)
	p.step(t)
	p.unitAnswer(t, revise)
	p.step(t)
	if v := p.roundVerdict(t, fid, 1); v.Verdict != grade.NeedsRevision || !strings.Contains(v.Feedback, "want 2, got 3") {
		t.Errorf("round 1 = %+v", v)
	}
}

func TestRoundsUnusableVerdict(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, satisfied)
	p.answer(t, 2, `{"verdict":"satisfied","criteria":[]}`)
	p.answer(t, 3, satisfied)
	p.step(t)
	p.noRoundVerdict(t, ftid(2), 1) // retrying: no verdict yet
	if err := p.core.Finish(p.graders(t)[2].Address, 0); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	v := p.roundVerdict(t, ftid(2), 1)
	if v.Verdict != grade.Failed || v.Feedback != "grader gave no usable verdict twice: no verdict written" {
		t.Errorf("round 1 = %+v, want the failed verdict", v)
	}
}

func TestRoundsNotRewritten(t *testing.T) {
	p := newJobProject(t, 3)
	p.step(t)
	p.answer(t, 1, satisfied)
	p.step(t) // collects 01's verdict; 02 and 03 still grading
	path := grade.RoundVerdictPath(p.root, ftid(1), 1)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	p.step(t)
	p.step(t)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("round file changed:\n%s\nwas\n%s", after, before)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("round file rewritten: %v, %v", fi.ModTime(), err)
	}
}
