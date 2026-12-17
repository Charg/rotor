package merge_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// fakeVerifier is a merge.Verifier that starts nothing: a test writes the verdict (finish).
type fakeVerifier struct {
	starts, stops int
	targets       []string
	verdict       string // the last Start's verdict path
	dead          bool   // Alive says the run ended
	live          map[merge.VerifyRun]bool
	noSlot        bool // Start finds no free slot
}

func (f *fakeVerifier) Start(_ context.Context, _ *job.Job, target, verdict string) (merge.VerifyRun, error) {
	if f.noSlot {
		return merge.VerifyRun{}, slot.ErrNone
	}
	f.starts++
	f.targets = append(f.targets, target)
	f.verdict = verdict
	run := merge.VerifyRun{Terminal: "t" + target[:7], Worktree: "/wt/landing"}
	if f.live == nil {
		f.live = map[merge.VerifyRun]bool{}
	}
	f.live[run] = true
	return run, nil
}

func (f *fakeVerifier) Alive(_ context.Context, run merge.VerifyRun) (bool, error) {
	return f.live[run] && !f.dead, nil
}

func (f *fakeVerifier) Stop(ctx context.Context, _ *job.Job, run merge.VerifyRun) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.stops++
	delete(f.live, run)
	return nil
}

// finish writes v as the last run's verdict.
func (f *fakeVerifier) finish(t *testing.T, v grade.Verdict) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.verdict, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

var satisfied = grade.Verdict{Verdict: grade.Satisfied, Criteria: []grade.Criterion{{Text: "`true` passes", Met: true, Evidence: "ok"}}}

// verifyProject is autoProject with a fake verifier, the base moved on origin since grading.
func verifyProject(t *testing.T, moved bool) (*merge.Watcher, *fakeVerifier, string, func() string) {
	t.Helper()
	cfg, bare, w, _ := autoProject(t)
	v := &fakeVerifier{}
	w.Verifier = v
	if moved {
		pushFromClone(t, bare, "remote.txt")
	}
	return w, v, cfg.Data, func() string { return testutil.Git(t, bare, "rev-parse", "main") }
}

func TestAutoAcceptNoVerifyWhenBaseUnchanged(t *testing.T) {
	w, v, data, _ := verifyProject(t, false)
	if _, err := w.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if v.starts != 0 || status(t, data).Status != ticket.Done {
		t.Fatalf("starts %d, status %s; want pushed without verify", v.starts, status(t, data).Status)
	}
}

func TestAutoAcceptVerifiesWhenBaseMoved(t *testing.T) {
	w, v, data, origin := verifyProject(t, true)
	ctx := t.Context()
	before := origin()
	detail, err := w.WatchMerge(ctx, id1)
	if err != nil || !strings.Contains(detail, "verifying") {
		t.Fatalf("WatchMerge = %q, %v", detail, err)
	}
	if v.starts != 1 || origin() != before {
		t.Fatalf("starts %d, origin moved %v", v.starts, origin() != before)
	}
	if a := autoRecord(t, data); a.State != merge.AutoVerifying || a.Verify == nil || a.Verify.State != merge.VerifyRunning ||
		a.Verify.Target != v.targets[0] {
		t.Fatalf("record %+v", a)
	}

	// Still running, as after a restart: no second run, nothing logged, nothing pushed.
	fresh := &merge.Watcher{Config: w.Config, Git: w.Git, Now: w.Now, Verifier: v}
	for range 2 {
		if detail, err := fresh.WatchMerge(ctx, id1); err != nil || detail != "" {
			t.Fatalf("WatchMerge while running = %q, %v", detail, err)
		}
	}
	if v.starts != 1 || origin() != before {
		t.Fatalf("starts %d after restarts, origin moved %v", v.starts, origin() != before)
	}

	v.finish(t, satisfied)
	if _, err := fresh.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, data).Status; s != ticket.Done || origin() != v.targets[0] {
		t.Fatalf("status %s, origin %s; want the verified target %s pushed", s, origin(), v.targets[0])
	}
	if v.stops != 1 || len(v.live) != 0 {
		t.Fatalf("stops %d, live %v; want the run stopped", v.stops, v.live)
	}
}

func TestAutoAcceptVerifyFailsBounces(t *testing.T) {
	w, v, data, origin := verifyProject(t, true)
	ctx := t.Context()
	before := origin()
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	v.finish(t, grade.Verdict{Verdict: grade.NeedsRevision, Feedback: "Verify command `just test` failed. The last lines:\n\nFAIL: TestThing",
		Criteria: []grade.Criterion{{Text: "`just test` passes", Evidence: "FAIL"}}})
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	f := status(t, data)
	if f.Status != ticket.InProgress || f.Attempts != 1 {
		t.Fatalf("status %s, attempts %d; want in-progress, 1", f.Status, f.Attempts)
	}
	if origin() != before {
		t.Fatal("pushed a target that failed verify")
	}
	if v.stops != 1 || len(v.live) != 0 {
		t.Fatalf("stops %d; want the run stopped", v.stops)
	}
	fb, err := ticket.PendingFeedback(data, id1)
	if err != nil || !strings.Contains(fb, "FAIL: TestThing") || !strings.Contains(fb, "revision attempt 1/3") {
		t.Fatalf("feedback %q (%v)", fb, err)
	}
	if ev := lastEvent(t, data); !strings.Contains(ev.Detail, "pre-push verify of") || ev.To != string(ticket.InProgress) {
		t.Fatalf("event %+v", ev)
	}
}

// A run that ends without a verdict stalls once and pushes nothing.
func TestAutoAcceptVerifyLost(t *testing.T) {
	w, v, data, origin := verifyProject(t, true)
	ctx := t.Context()
	before := origin()
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	v.dead = true
	for range 3 {
		if _, err := w.WatchMerge(ctx, id1); err != nil {
			t.Fatal(err)
		}
	}
	if got := autoStalls(t, data); len(got) != 1 || !strings.Contains(got[0].Detail, "without a verdict") {
		t.Fatalf("stalls %+v", got)
	}
	if v.starts != 1 || v.stops != 1 || origin() != before || status(t, data).Status != ticket.Merging {
		t.Fatalf("starts %d, stops %d, origin moved %v, status %s", v.starts, v.stops, origin() != before, status(t, data).Status)
	}
}

// A new target (the base moved again) stops the old run and verifies the new one.
func TestAutoAcceptVerifyNewTarget(t *testing.T) {
	w, v, data, _ := verifyProject(t, true)
	ctx := t.Context()
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	commitOn(t, w.Config.Root, branch, "four.txt")
	approve(t, w.Config) // graded and reviewed again
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if v.starts != 2 || v.stops != 1 || v.targets[0] == v.targets[1] {
		t.Fatalf("starts %d, stops %d, targets %v", v.starts, v.stops, v.targets)
	}
	if a := autoRecord(t, data); a.Verify.Target != v.targets[1] {
		t.Fatalf("record %+v", a)
	}
}

// A person's accept never runs the pre-push verify.
func TestHumanAcceptSkipsVerify(t *testing.T) {
	w, v, data, origin := verifyProject(t, true)
	res, err := merge.MergeLocal(t.Context(), w.Git, w.Config, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.starts != 0 || origin() != res.Commit || status(t, data).Status != ticket.Done {
		t.Fatalf("starts %d, origin %s, want %s", v.starts, origin(), res.Commit)
	}
}
