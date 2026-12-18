package reconcile_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// fakeDirector records the director steps a pass takes.
type fakeDirector struct {
	mu    sync.Mutex
	calls []string
	// tickErr is what Tick fails with, nil for success.
	tickErr error
}

func (f *fakeDirector) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeDirector) Tick(_ context.Context, a director.Action) (string, error) {
	var kinds []string
	for _, t := range a.Triggers {
		kinds = append(kinds, string(t.Kind))
	}
	s := "tick " + a.Goal + " [" + strings.Join(kinds, " ") + "]"
	if a.Retry {
		s += " retry"
	}
	f.add(s)
	return "", f.tickErr
}

func (f *fakeDirector) Collect(_ context.Context, slug string) (string, error) {
	f.add("collect " + slug)
	return "", nil
}

func (f *fakeDirector) Measure(_ context.Context, slug string) (string, error) {
	f.add("measure " + slug)
	return "", nil
}

func (f *fakeDirector) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// writeTickRecord writes goal slug's tick record.
func writeTickRecord(t *testing.T, root, slug string, rec director.TickRecord) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	path := director.TickPath(root, slug)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendEvents(t *testing.T, root string, evs ...events.Event) {
	t.Helper()
	for _, e := range evs {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
}

func directorReconciler(root string, now time.Time) (*reconcile.Reconciler, *fakeDirector) {
	fd := &fakeDirector{}
	return &reconcile.Reconciler{Config: newConfig(root, 2), Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{root},
		Director: fd, Now: func() time.Time { return now }}, fd
}

// An active goal that has never ticked gets its first tick at once; without a Director hook it
// gets none; a draft goal gets none.
func TestPassFirstTick(t *testing.T) {
	root := t.TempDir()
	writeGoal(t, root, "port", "active")
	writeGoal(t, root, "docs", "draft")
	r, fd := directorReconciler(root, time.Now())
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if got, want := fd.got(), []string{"tick port [started queue-low]"}; !slices.Equal(got, want) {
		t.Errorf("director calls = %q, want %q", got, want)
	}

	r.Director = nil
	s, err := r.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if d := reconcile.Decide(s); len(d.Actions) != 0 || len(d.Goals) != 0 {
		t.Errorf("without a Director: actions %v, goal waits %v", d.Actions, d.Goals)
	}
}

// After a tick ran, a goal job's ready queue below queue_depth alone doesn't fire another; a goal job
// that finished does, once its trigger settled for the quiet window and the gap since the last tick
// passed. Until then the goal waits, with the time it may start.
func TestPassTickTriggers(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	writeGoal(t, root, "port", "active", "queue_depth: 3")
	writeJob(t, root, 1, ticket.Ready, "goal: port", "created_by: tick 1")
	writeJob(t, root, 2, ticket.Done, "goal: port", "created_by: tick 1")
	writeTickRecord(t, root, "port", director.TickRecord{N: 1, State: director.TickDone,
		Started: now.Add(-time.Hour), Since: now.Add(-time.Hour), Ended: now.Add(-50 * time.Minute)})
	r, fd := directorReconciler(root, now)
	p := r.Pass(t.Context())
	if p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fd.got(); len(got) != 0 {
		t.Fatalf("a low queue alone after a tick: director calls %q, want none", got)
	}

	appendEvents(t, root, events.Event{TS: now.Add(-30 * time.Second), Ticket: "00002", From: "merging", To: "done", Actor: "rotor"})
	p = r.Pass(t.Context())
	if got := fd.got(); len(got) != 0 {
		t.Fatalf("a fresh trigger: director calls %q, want none yet", got)
	}
	if len(p.Goals) != 1 || p.Goals[0].Kind != reconcile.WaitTick || p.Goals[0].Goal != "port" ||
		!p.Goals[0].Until.Equal(now.Add(-30*time.Second).Add(2*time.Minute)) {
		t.Fatalf("goal waits = %+v, want port settling until quiet after the trigger", p.Goals)
	}

	r.Now = func() time.Time { return now.Add(2 * time.Minute) }
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if got, want := fd.got(), []string{"tick port [job-done queue-low]"}; !slices.Equal(got, want) {
		t.Errorf("director calls = %q, want %q", got, want)
	}
}

// A pause holds a due tick back as WaitPaused; the stop triggers aren't held back.
func TestPassTickPaused(t *testing.T) {
	root := t.TempDir()
	writeGoal(t, root, "port", "active")
	if err := pause.Set(root, pause.State{}); err != nil {
		t.Fatal(err)
	}
	r, fd := directorReconciler(root, time.Now())
	p := r.Pass(t.Context())
	if p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fd.got(); len(got) != 0 {
		t.Errorf("paused: director calls %q", got)
	}
	if len(p.Goals) != 1 || p.Goals[0].Kind != reconcile.WaitPaused {
		t.Errorf("goal waits = %+v, want port paused", p.Goals)
	}
}

// The account hold holds a due tick back as WaitLimited, until the hold lifts.
func TestPassTickLimited(t *testing.T) {
	root := t.TempDir()
	writeGoal(t, root, "port", "active")
	now := time.Now()
	if _, err := limit.Raise(root, cost.Refused{Kind: cost.RefusalLimit}, limit.Agent{Terminal: "other", Role: hc.RoleGrader},
		limit.Backoff{Limit: time.Hour}, now); err != nil {
		t.Fatal(err)
	}
	r, fd := directorReconciler(root, now.Add(time.Minute))
	p := r.Pass(t.Context())
	if p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fd.got(); len(got) != 0 {
		t.Errorf("limited: director calls %q", got)
	}
	if len(p.Goals) != 1 || p.Goals[0].Kind != reconcile.WaitLimited || p.Goals[0].Until.IsZero() {
		t.Errorf("goal waits = %+v, want port limited until the hold lifts", p.Goals)
	}
}

// A tick that fails to start backs the goal off: the next pass waits as WaitBackoff and starts none.
func TestPassTickBackoff(t *testing.T) {
	root := t.TempDir()
	writeGoal(t, root, "port", "active")
	r, fd := directorReconciler(root, time.Now())
	fd.tickErr = errors.New("no core")
	r.Pass(t.Context())
	if got := fd.got(); len(got) != 1 {
		t.Fatalf("director calls = %q, want one tick", got)
	}
	p := r.Pass(t.Context())
	if got := fd.got(); len(got) != 1 {
		t.Errorf("backed off: director calls %q, want no second tick", got)
	}
	if len(p.Goals) != 1 || p.Goals[0].Kind != reconcile.WaitBackoff || p.Goals[0].Goal != "port" {
		t.Errorf("goal waits = %+v, want port backing off", p.Goals)
	}
}

// A goal whose spend can't be read starts no tick (its budget and stall triggers can't be judged),
// and one whose facts can't be read plans nothing: both wait as WaitGoalFacts.
func TestDecideGoalFactsUnknown(t *testing.T) {
	now := time.Now()
	s := reconcile.State{Now: now, Directing: true,
		Directors:   []director.Facts{{Slug: "port", Goal: goal.Frontmatter{Status: goal.Active}, Now: now}},
		DirectorErr: map[string]string{"docs": "bad tick.json"}}
	if d := reconcile.Decide(s); len(d.Actions) != 1 || d.Actions[0].Kind != reconcile.Tick {
		t.Fatalf("decide = %+v, want port's tick", d)
	}
	s.Goals.SpendErr = map[string]string{"port": "no transcripts"}
	d := reconcile.Decide(s)
	if len(d.Actions) != 0 {
		t.Errorf("actions = %+v, want no tick with spend unknown", d.Actions)
	}
	if len(d.Goals) != 2 || d.Goals[0].Goal != "docs" || d.Goals[0].Kind != reconcile.WaitGoalFacts ||
		d.Goals[1].Goal != "port" || d.Goals[1].Kind != reconcile.WaitGoalFacts || !strings.Contains(d.Goals[1].Reason, "no transcripts") {
		t.Errorf("goal waits = %+v", d.Goals)
	}
}

// Three goal jobs failing in a row hold the goal (held, hold failures), through goal.Transition,
// whose event names the reason; a held goal gets no tick.
func TestPassGoalHold(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	writeGoal(t, root, "port", "active")
	for n := 1; n <= 3; n++ {
		writeJob(t, root, n, ticket.Failed, "goal: port", "created_by: tick 1")
	}
	writeTickRecord(t, root, "port", director.TickRecord{N: 1, State: director.TickDone,
		Started: now.Add(-time.Hour), Since: now.Add(-time.Hour), Ended: now.Add(-50 * time.Minute)})
	appendEvents(t, root,
		events.Event{TS: now.Add(-2 * time.Hour), Ticket: goal.EventKey("port"), From: "draft", To: "active", Actor: "human"},
		events.Event{TS: now.Add(-40 * time.Minute), Ticket: "00001", From: "in-progress", To: "failed", Actor: "rotor"},
		events.Event{TS: now.Add(-30 * time.Minute), Ticket: "00002", From: "in-progress", To: "failed", Actor: "rotor"},
		events.Event{TS: now.Add(-20 * time.Minute), Ticket: "00003", From: "in-progress", To: "failed", Actor: "rotor"},
	)
	r, fd := directorReconciler(root, now)
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	g, err := goal.Load(root, "port")
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != goal.Held || g.Hold != goal.HoldFailures {
		t.Errorf("goal = %s hold %q, want held for failures", g.Status, g.Hold)
	}
	if got := fd.got(); len(got) != 0 {
		t.Errorf("director calls = %q, want none for a held goal", got)
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	last := evs[len(evs)-1]
	if last.Ticket != goal.EventKey("port") || last.To != "held" || last.Detail != "hold: failures; 3 goal jobs failed in a row" {
		t.Errorf("last event = %+v", last)
	}
	// Resumed by a person, it isn't held again for the same failures.
	if _, _, err := goal.Transition(root, goal.Request{Slug: "port", To: goal.Active, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if g, _ := goal.Load(root, "port"); g.Status != goal.Active {
		t.Errorf("resumed goal = %s, want it to stay active", g.Status)
	}
}

// A tick whose agent ended is collected, even in a held goal.
func TestPassCollectsEndedTick(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	writeGoal(t, root, "port", "held", "hold: paused")
	writeTickRecord(t, root, "port", director.TickRecord{N: 2, Started: now.Add(-time.Hour), Terminal: "t-gone"})
	r, fd := directorReconciler(root, now)
	if p := r.Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if got, want := fd.got(), []string{"collect port"}; !slices.Equal(got, want) {
		t.Errorf("director calls = %q, want %q", got, want)
	}
}
