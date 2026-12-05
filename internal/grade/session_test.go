package grade_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
)

var uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`)

// A grader command's {session} becomes a fresh UUID per grader, kept in its record and in the
// step's note (the start event's detail); a retry gets a new one.
func TestJobGraderSession(t *testing.T) {
	p := newJobProject(t, 3)
	p.cfg.Grader.Command = []string{"grader-agent", "--session-id", "{session}"}
	detail := p.step(t)
	seen := map[string]bool{}
	for n, g := range p.graders(t) {
		rec, err := grade.LoadGraderRecord(p.root, ftid(n))
		if err != nil || !uuidRe.MatchString(rec.Session) {
			t.Fatalf("grader %02d record = %+v, %v", n, rec, err)
		}
		if seen[rec.Session] {
			t.Errorf("session %s shared", rec.Session)
		}
		seen[rec.Session] = true
		if got := g.Argv; len(got) != 3 || got[2] != rec.Session {
			t.Errorf("grader %02d argv = %q, want session %s", n, got, rec.Session)
		}
		if want := "grader " + g.Address + " for " + ftid(n).String() + ", session " + rec.Session; !strings.Contains(detail, want) {
			t.Errorf("detail = %q, want %q in it", detail, want)
		}
	}

	// 01's grader finishes without a verdict: its retry gets a session of its own.
	first, _ := grade.LoadGraderRecord(p.root, ftid(1))
	if err := p.core.SetStatus(p.graders(t)[1].Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	p.answer(t, 1, "")
	detail = p.step(t)
	retry, _ := grade.LoadGraderRecord(p.root, ftid(1))
	if !uuidRe.MatchString(retry.Session) || retry.Session == first.Session {
		t.Errorf("retry session = %q, first %q", retry.Session, first.Session)
	}
	if !strings.Contains(detail, "retrying with grader "+retry.Terminal+", session "+retry.Session) {
		t.Errorf("detail = %q", detail)
	}
}

// A grader command without the placeholder runs as configured and records no session.
func TestJobGraderNoSession(t *testing.T) {
	p := newJobProject(t, 3)
	if detail := p.step(t); strings.Contains(detail, "session") {
		t.Errorf("detail = %q", detail)
	}
	for n := range p.graders(t) {
		if rec, _ := grade.LoadGraderRecord(p.root, ftid(n)); rec.Session != "" {
			t.Errorf("grader %02d session = %q", n, rec.Session)
		}
	}
}
