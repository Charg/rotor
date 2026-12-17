package limit_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
)

var (
	t0      = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	backoff = limit.Backoff{Limit: time.Hour, Throttle: 5 * time.Minute}
	worker  = limit.Agent{Terminal: "t1", Role: "worker", Job: "00002", Session: "s1", Turn: 3}
	grader  = limit.Agent{Terminal: "t2", Role: "grader", Job: "00002", Subject: "00002/01", Session: "s2", Turn: 1}
)

func refused(kind cost.RefusalKind, typ string) cost.Refused {
	return cost.Refused{Kind: kind, RateLimitType: typ, Text: "refused", At: t0.Add(-time.Hour)}
}

func raise(t *testing.T, data string, r cost.Refused, a limit.Agent, at time.Time) bool {
	t.Helper()
	changed, err := limit.Raise(data, r, a, backoff, at)
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func read(t *testing.T, data string) limit.State {
	t.Helper()
	s, err := limit.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRaiseLimit(t *testing.T) {
	data := t.TempDir()
	if s := read(t, data); s.Up() || s.Holds(t0) || s.String() != "no hold" {
		t.Fatalf("no file: %+v", s)
	}
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), worker, t0)
	s := read(t, data)
	if s.Kind != cost.RefusalLimit || s.RateLimitType != "five_hour" || !s.Seen.Equal(t0) || !s.Lifts.Equal(t0.Add(time.Hour)) ||
		len(s.Interrupted) != 1 || s.Interrupted[0] != worker {
		t.Fatalf("hold = %+v", s)
	}
	if !s.Holds(t0.Add(59*time.Minute)) || s.Holds(t0.Add(time.Hour)) {
		t.Errorf("Holds wrong around %v", s.Lifts)
	}
	// A second agent refused later extends the lift time; a throttle doesn't weaken the kind.
	raise(t, data, refused(cost.RefusalThrottle, ""), grader, t0.Add(10*time.Minute))
	s = read(t, data)
	if s.Kind != cost.RefusalLimit || !s.Lifts.Equal(t0.Add(time.Hour)) || len(s.Interrupted) != 2 {
		t.Fatalf("after a throttle: %+v", s)
	}
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), grader, t0.Add(20*time.Minute))
	if s = read(t, data); !s.Lifts.Equal(t0.Add(80*time.Minute)) || len(s.Interrupted) != 2 {
		t.Fatalf("after a later limit: %+v", s)
	}
	// Other kinds raise nothing.
	for _, k := range []cost.RefusalKind{cost.RefusalOther, cost.RefusalPoisoned} {
		if raise(t, data, refused(k, ""), limit.Agent{Terminal: "t9"}, t0) {
			t.Errorf("%s raised the hold", k)
		}
	}
}

// Throttling holds for throttle_backoff; an expired login holds until cleared and is the
// strongest kind.
func TestRaiseThrottleAndAuth(t *testing.T) {
	data := t.TempDir()
	raise(t, data, refused(cost.RefusalThrottle, ""), worker, t0)
	if s := read(t, data); s.Kind != cost.RefusalThrottle || !s.Lifts.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("throttle = %+v", s)
	}
	raise(t, data, refused(cost.RefusalAuth, ""), grader, t0.Add(time.Minute))
	s := read(t, data)
	if s.Kind != cost.RefusalAuth || !s.Lifts.IsZero() || !s.Holds(t0.Add(1000*time.Hour)) {
		t.Fatalf("auth = %+v", s)
	}
	if !strings.Contains(s.String(), "expired login") || !strings.Contains(s.String(), "until rotor resume") {
		t.Errorf("String = %q", s.String())
	}
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), worker, t0.Add(2*time.Minute))
	if s := read(t, data); s.Kind != cost.RefusalAuth || !s.Lifts.IsZero() {
		t.Errorf("a limit weakened the auth hold: %+v", s)
	}
}

// Clear lowers the hold at once and forgets what mgmt heard, keeping the interrupted agents to
// tell them to carry on.
func TestClear(t *testing.T) {
	data := t.TempDir()
	if _, err := limit.Clear(data); err != nil {
		t.Fatalf("clearing no hold: %v", err)
	}
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), worker, t0)
	prev, err := limit.Clear(data)
	if err != nil || prev.Kind != cost.RefusalLimit {
		t.Fatalf("Clear = %+v, %v", prev, err)
	}
	s := read(t, data)
	if s.Up() || s.Holds(t0) || len(s.Escalated) != 0 || len(s.Interrupted) != 1 {
		t.Fatalf("cleared = %+v", s)
	}
}

func escalations(t *testing.T, data string) []string {
	t.Helper()
	evs, err := events.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	store, err := job.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range escalate.Detect(store, evs) {
		if e.Event == escalate.Limited {
			out = append(out, e.Line())
		}
	}
	return out
}

// mgmt hears of a limit hold once per rateLimitType, however often it is raised again after it
// lifts, and of every auth hold; throttling never. Raising, raising again and lowering are logged.
func TestRaiseEscalation(t *testing.T) {
	data := t.TempDir()
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), worker, t0)
	// It lifts, and the resumed worker is refused again: raised again, not told again.
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), worker, t0.Add(2*time.Hour))
	if got := escalations(t, data); len(got) != 1 || !strings.Contains(got[0], "rotor: limited limit (five_hour) - ") {
		t.Fatalf("escalations = %q, want one five_hour", got)
	}
	raise(t, data, refused(cost.RefusalLimit, "seven_day"), grader, t0.Add(2*time.Hour+time.Minute))
	if got := escalations(t, data); len(got) != 2 || !strings.Contains(got[1], "limit (seven_day)") {
		t.Fatalf("escalations = %q, want five_hour and seven_day", got)
	}
	throttled := t.TempDir()
	raise(t, throttled, refused(cost.RefusalThrottle, ""), worker, t0)
	raise(t, throttled, refused(cost.RefusalThrottle, ""), worker, t0.Add(time.Hour))
	if got := escalations(t, throttled); len(got) != 0 {
		t.Errorf("throttling escalated: %q", got)
	}
	evs, _ := events.Read(throttled)
	if len(evs) != 2 || !strings.HasPrefix(evs[0].Detail, "limit: hold raised: throttle; worker t1 of 00002 refused; lifts at ") {
		t.Errorf("throttle events = %+v", evs)
	}
}

func TestAuthEscalatesEveryHold(t *testing.T) {
	data := t.TempDir()
	raise(t, data, refused(cost.RefusalAuth, ""), worker, t0)
	raise(t, data, refused(cost.RefusalAuth, ""), grader, t0.Add(time.Minute)) // the same hold
	got := escalations(t, data)
	if len(got) != 1 || !strings.Contains(got[0], "log in with claude, then `rotor resume`") {
		t.Fatalf("escalations = %q", got)
	}
	// rotor resume (whose clear is logged) and a second expired login: told again.
	if _, err := limit.Clear(data); err != nil {
		t.Fatal(err)
	}
	if err := events.Append(data, events.Event{Actor: "human", Detail: limit.ClearedPrefix + " by chris: expired login"}); err != nil {
		t.Fatal(err)
	}
	raise(t, data, refused(cost.RefusalAuth, ""), worker, t0.Add(time.Hour))
	if got := escalations(t, data); len(got) != 1 {
		t.Fatalf("after the clear, escalations = %q, want only the new one", got)
	}
	recs := 0
	evs, _ := events.Read(data)
	for _, e := range evs {
		if _, ok := limit.ParseEscalation(e.Detail); ok {
			recs++
		}
	}
	if recs != 2 {
		t.Errorf("%d raises told mgmt, want 2", recs)
	}
}

// writeTranscript writes session's transcript under a Claude Code config directory of the test's
// own.
func writeTranscript(t *testing.T, session, fixture string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "cost", "testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-wt", session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Check reads an idle turn's transcript once: a second check of the same turn (another step, or a
// restart) answers from the record and raises nothing again, even after the hold was cleared.
func TestCheckOncePerTurn(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	data := t.TempDir()
	writeTranscript(t, "s1", "refusal-limit.jsonl")
	r, ok, err := limit.Check(data, worker, backoff, t0)
	if err != nil || !ok || r.Kind != cost.RefusalLimit {
		t.Fatalf("Check = %+v, %v, %v", r, ok, err)
	}
	if !read(t, data).Holds(t0) {
		t.Fatal("no hold")
	}
	if _, err := limit.Clear(data); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, "s1", "refusal-none.jsonl")
	r, ok, err = limit.Check(data, worker, backoff, t0.Add(time.Minute))
	if err != nil || !ok || r.Kind != cost.RefusalLimit {
		t.Fatalf("second Check = %+v, %v, %v; want the recorded refusal", r, ok, err)
	}
	if read(t, data).Up() {
		t.Error("the same turn raised the hold again")
	}
	// The next turn is read afresh.
	next := worker
	next.Turn++
	if _, ok, err := limit.Check(data, next, backoff, t0); err != nil || ok {
		t.Errorf("next turn = %v, %v; want no refusal", ok, err)
	}
	// No session, or no transcript: no refusal.
	for _, a := range []limit.Agent{{Terminal: "t5", Turn: 1}, {Terminal: "t6", Session: "gone", Turn: 1}} {
		if _, ok, err := limit.Check(data, a, backoff, t0); err != nil || ok {
			t.Errorf("%+v: %v, %v", a, ok, err)
		}
	}
	if err := limit.Prune(data, func(term string) bool { return term == "t1" }); err != nil {
		t.Fatal(err)
	}
	turns, err := limit.LoadTurns(data)
	if err != nil || len(turns) != 1 || turns["t1"].Turn != next.Turn {
		t.Errorf("turns after prune = %+v, %v", turns, err)
	}
	if got := slices.Sorted(func(yield func(string) bool) {
		for k := range turns {
			if !yield(k) {
				return
			}
		}
	}); !slices.Equal(got, []string{"t1"}) {
		t.Errorf("terminals = %q", got)
	}
}

// The resume bookkeeping: Check doesn't read a resumed agent's turn up to its note's, Lower waits
// for every interrupted agent, and a refused resumed agent is interrupted again, not watched.
func TestResumeBookkeeping(t *testing.T) {
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	fixture, err := os.ReadFile("../cost/testdata/refusal-limit.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(claude, "projects", "-wt", worker.Session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), worker, t0)
	raise(t, data, refused(cost.RefusalLimit, "five_hour"), grader, t0)
	if err := limit.Resumed(data, worker.Terminal, worker.Turn); err != nil {
		t.Fatal(err)
	}
	evs := func() int { e, _ := events.Read(data); return len(e) }
	before := evs()
	// The grader is still owed its note: the hold stays up, nothing is logged.
	if err := limit.Lower(data, 1, 0, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s := read(t, data); !s.Up() || evs() != before {
		t.Fatalf("lowered with an agent left to tell: %+v", s)
	}
	if err := limit.Gone(data, grader.Terminal); err != nil {
		t.Fatal(err)
	}
	if err := limit.Lower(data, 1, 1, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s := read(t, data); s.Up() || len(s.Resumed) != 1 {
		t.Fatalf("after lowering: %+v", s)
	}
	// The turn the resume note went in at ended on the old refusal: it isn't read again.
	if r, ok, err := limit.Check(data, worker, backoff, t0.Add(2*time.Hour)); err != nil || ok {
		t.Fatalf("Check = %+v, %v, %v; want nothing", r, ok, err)
	}
	if s := read(t, data); s.Up() {
		t.Fatalf("the old turn raised the hold again: %+v", s)
	}
	// The turn after it is read: refused again, the worker is interrupted, no longer watched.
	next := worker
	next.Turn++
	if _, ok, err := limit.Check(data, next, backoff, t0.Add(2*time.Hour)); err != nil || !ok {
		t.Fatalf("Check of the next turn = %v, %v", ok, err)
	}
	s := read(t, data)
	if !s.Up() || len(s.Interrupted) != 1 || s.Interrupted[0].Terminal != worker.Terminal || len(s.Resumed) != 0 {
		t.Errorf("after a refused resumed turn: %+v", s)
	}

	// Raise itself moves a resumed agent it is told of back to Interrupted.
	data2 := t.TempDir()
	raise(t, data2, refused(cost.RefusalLimit, "five_hour"), grader, t0)
	if err := limit.Resumed(data2, grader.Terminal, grader.Turn); err != nil {
		t.Fatal(err)
	}
	raise(t, data2, refused(cost.RefusalLimit, "five_hour"), grader, t0.Add(time.Minute))
	if s := read(t, data2); len(s.Interrupted) != 1 || len(s.Resumed) != 0 {
		t.Errorf("Raise of a resumed agent: %+v", s)
	}
}
