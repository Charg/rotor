package review_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/review"
)

// transcript makes session end on the refusal fixture of kind, under a Claude Code config
// directory of the test's own.
func transcript(t *testing.T, session, kind string) {
	t.Helper()
	body, err := os.ReadFile("../cost/testdata/refusal-" + kind + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-wt-00002", session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A reviewer whose turn ended on the account's usage limit gives no findings, but isn't counted
// unusable: no round file, no retry, its terminal stays open, and the hold goes up. Under the hold
// the judge doesn't start.
func TestStageReviewerRefusedRaisesHold(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	p := newProject(t, "correctness", "security")
	p.step(t)
	rec, err := review.LoadRecord(p.data, serial, "security")
	if err != nil || rec.Session == "" {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	transcript(t, rec.Session, "limit")
	p.answer(t, "correctness", noFindings)
	p.answer(t, "security", "")
	p.step(t)
	p.step(t)
	if got := p.runs(); got["security"] != 1 || got[review.Judge] != 0 {
		t.Errorf("runs = %v, want no retry and no judge", got)
	}
	if _, err := os.Stat(review.RoundPath(p.data, serial, "security", 1)); err == nil {
		t.Errorf("security's round file written")
	}
	after, _ := review.LoadRecord(p.data, serial, "security")
	if after.Retries != 0 || after.State != review.Running || after.Terminal != rec.Terminal {
		t.Errorf("record = %+v, want it untouched", after)
	}
	if term, ok := p.agents(t)["security"]; !ok || !term.Live() {
		t.Errorf("security closed")
	}
	s, err := limit.Read(p.data)
	if err != nil || s.Kind != cost.RefusalLimit || len(s.Interrupted) != 1 || s.Interrupted[0].Terminal != rec.Terminal {
		t.Fatalf("hold = %+v, %v", s, err)
	}
}

// Under the hold, the judge doesn't start once every reviewer has reported.
func TestStageJudgeHeld(t *testing.T) {
	p := newProject(t, "correctness")
	p.step(t)
	a := limit.Agent{Terminal: "g9", Role: hc.RoleGrader, Job: "00009", Subject: "00009/01", Turn: 1}
	if _, err := limit.Raise(p.data, cost.Refused{Kind: cost.RefusalLimit}, a, limit.Backoff{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	p.answer(t, "correctness", noFindings)
	p.step(t)
	p.step(t)
	if got := p.runs(); got[review.Judge] != 0 {
		t.Errorf("runs = %v, want no judge under the hold", got)
	}
	if _, err := os.Stat(review.RoundPath(p.data, serial, "correctness", 1)); err != nil {
		t.Errorf("correctness not collected: %v", err)
	}
}
