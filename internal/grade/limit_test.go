package grade_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
)

// limitRefusal is the last entry of a session Claude Code refused on the account's five-hour
// limit (anthropics/claude-code#94577; see internal/cost/testdata).
const limitRefusal = `{"type":"assistant","timestamp":"2026-12-01T10:00:10.000Z","message":{"model":"<synthetic>","role":"assistant",` +
	`"content":[{"type":"text","text":"You've hit your session limit · resets 2am (America/New_York)"}]},"error":"rate_limit",` +
	`"isApiErrorMessage":true,"quotaLimits":{"status":"rejected","rateLimitType":"five_hour"}}` + "\n"

// transcript writes session's transcript under a Claude Code config directory of the test's own.
func transcript(t *testing.T, session, body string) {
	t.Helper()
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" || !filepath.IsAbs(dir) {
		dir = t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", dir)
	}
	path := filepath.Join(dir, "projects", "-wt-00002", session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A grader whose turn ended on the account's usage limit gives no verdict, but its round isn't
// unusable: no verdict or round file, no retry, its terminal stays open, and the hold goes up.
func TestJobGraderRefusedRaisesHold(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	p := newJobProject(t, 3)
	p.cfg.Grader.Command = []string{"grader-agent", "--session-id", "{session}"}
	p.step(t)
	g := p.graders(t)[1]
	rec, err := grade.LoadGraderRecord(p.data, ftid(1))
	if err != nil || rec.Session == "" {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	transcript(t, rec.Session, limitRefusal)
	if err := p.core.SetStatus(g.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	p.answer(t, 1, "")
	for range 2 {
		if detail := p.step(t); detail != "" {
			t.Errorf("step = %q, want nothing", detail)
		}
	}
	for _, path := range []string{grade.VerdictPath(p.data, ftid(1)), grade.RoundVerdictPath(p.data, ftid(1), 1)} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s written", path)
		}
	}
	after, _ := grade.LoadGraderRecord(p.data, ftid(1))
	if after.Retries != 0 || after.Unusable != "" || after.Done || after.Terminal != g.Address {
		t.Errorf("record = %+v, want it untouched", after)
	}
	if term, ok := p.graders(t)[1]; !ok || !term.Live() {
		t.Errorf("grader closed: %+v", term)
	}
	s, err := limit.Read(p.data)
	if err != nil || s.Kind != cost.RefusalLimit || s.RateLimitType != "five_hour" || len(s.Interrupted) != 1 ||
		s.Interrupted[0].Terminal != g.Address || s.Interrupted[0].Session != rec.Session {
		t.Fatalf("hold = %+v, %v", s, err)
	}

	// Under the hold, a grader that went idle with no verdict and no refusal isn't retried yet.
	rec2, _ := grade.LoadGraderRecord(p.data, ftid(2))
	transcript(t, rec2.Session, "")
	if err := p.core.SetStatus(p.graders(t)[2].Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	p.answer(t, 2, "")
	p.step(t)
	if r, _ := grade.LoadGraderRecord(p.data, ftid(2)); r.Retries != 0 || r.Terminal != rec2.Terminal {
		t.Errorf("02's grader was retried under the hold: %+v", r)
	}
}

// A grader told to carry on after the hold whose session can't (poisoned) is relaunched for the
// same round with a fresh session; the round isn't counted unusable and keeps its retries.
func TestJobGraderPoisonedAfterHoldRelaunched(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	p := newJobProject(t, 3)
	p.cfg.Grader.Command = []string{"grader-agent", "--session-id", "{session}"}
	p.step(t)
	g := p.graders(t)[1]
	rec, err := grade.LoadGraderRecord(p.data, ftid(1))
	if err != nil || rec.Session == "" {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	poisoned, err := os.ReadFile("../cost/testdata/refusal-poisoned.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	transcript(t, rec.Session, string(poisoned))
	term, err := p.core.Get(t.Context(), g.Address)
	if err != nil {
		t.Fatal(err)
	}
	s := limit.State{Resumed: []limit.Agent{{Terminal: g.Address, Role: hc.RoleGrader, Job: "00002", Subject: ftid(1).String(),
		Session: rec.Session, Turn: term.Turn}}}
	b, _ := json.Marshal(s)
	if err := os.MkdirAll(filepath.Dir(limit.Path(p.data)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(limit.Path(p.data), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.core.SetStatus(g.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	p.answer(t, 1, "")
	detail := p.step(t)
	if !strings.Contains(detail, "can't carry on after the usage limit; replaced by grader") || !strings.Contains(detail, rec.Session) {
		t.Errorf("step = %q", detail)
	}
	after, _ := grade.LoadGraderRecord(p.data, ftid(1))
	if after.Round != rec.Round || after.Retries != 0 || after.Unusable != "" || after.Done ||
		after.Terminal == g.Address || after.Session == "" || after.Session == rec.Session {
		t.Errorf("record = %+v, want a fresh grader for round %d", after, rec.Round)
	}
	if !strings.Contains(detail, after.Session) {
		t.Errorf("step = %q lacks the new session %s", detail, after.Session)
	}
	if _, err := os.Stat(grade.RoundVerdictPath(p.data, ftid(1), rec.Round)); err == nil {
		t.Errorf("round verdict written")
	}
	l, err := limit.Read(p.data)
	if err != nil || len(l.Resumed) != 1 || l.Resumed[0].Terminal != after.Terminal || !l.Resumed[0].Replaced {
		t.Errorf("hold = %+v, %v", l, err)
	}
	// The digest counts the replacement's session (cost.Refs reads the step's note).
	refs := cost.Refs([]events.Event{{Ticket: "00002", Actor: "rotor", Detail: "grade: " + detail}}, 2)
	if !slices.ContainsFunc(refs, func(r cost.Ref) bool { return r.Session == after.Session && r.Role == "grader" }) {
		t.Errorf("refs = %+v, want the replacement's session %s", refs, after.Session)
	}

	// The replacement breaks too: it is left as it is, not replaced again or counted.
	transcript(t, after.Session, string(poisoned))
	if err := p.core.SetStatus(after.Terminal, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	p.answer(t, 1, "")
	for range 2 {
		if d := p.step(t); d != "" {
			t.Errorf("step = %q, want nothing", d)
		}
	}
	last, _ := grade.LoadGraderRecord(p.data, ftid(1))
	if last.Terminal != after.Terminal || last.Retries != 0 || last.Unusable != "" || last.Done {
		t.Errorf("record = %+v, want it untouched", last)
	}
	if _, err := os.Stat(grade.RoundVerdictPath(p.data, ftid(1), rec.Round)); err == nil {
		t.Errorf("round verdict written")
	}
	if l, _ := limit.Read(p.data); len(l.Resumed) != 1 || l.Resumed[0].Watch != limit.WatchGaveUp {
		t.Errorf("resumed = %+v, want gave-up", l.Resumed)
	}
}
