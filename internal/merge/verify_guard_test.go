package merge_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

// With no Verifier wired, a target that needs verify is never pushed: WatchMerge fails and the
// job stays in merging.
func TestAutoAcceptNoVerifierPushesNothing(t *testing.T) {
	w, _, data, origin := verifyProject(t, true)
	w.Verifier = nil
	before := origin()
	if _, err := w.WatchMerge(t.Context(), id1); err == nil {
		t.Fatal("WatchMerge with no Verifier: want an error")
	}
	if origin() != before || status(t, data).Status != ticket.Merging {
		t.Fatal("pushed a target that needed verify with no Verifier")
	}
}

// An unreadable verdict is never taken as satisfied: nothing is pushed.
func TestAutoAcceptUnreadableVerdictPushesNothing(t *testing.T) {
	w, v, data, origin := verifyProject(t, true)
	ctx := t.Context()
	before := origin()
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v.verdict, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, _ = w.WatchMerge(ctx, id1)
	}
	if origin() != before || status(t, data).Status == ticket.Done {
		t.Fatalf("pushed after an unreadable verdict (status %s)", status(t, data).Status)
	}
}

// A satisfied verdict is pushed and its file removed: the record keeps what it said.
func TestAutoAcceptVerdictRemovedAfterCollect(t *testing.T) {
	w, v, data, _ := verifyProject(t, true)
	ctx := t.Context()
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	v.finish(t, satisfied)
	path := v.verdict
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if status(t, data).Status != ticket.Done {
		t.Fatalf("status %s, want done", status(t, data).Status)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("verdict file left behind (%v)", err)
	}
}

// racyVerifier's run writes its verdict and exits between the watcher's read and its Alive check.
type racyVerifier struct {
	fakeVerifier
	t *testing.T
}

func (r *racyVerifier) Alive(context.Context, merge.VerifyRun) (bool, error) {
	r.finish(r.t, satisfied)
	return false, nil
}

func TestAutoAcceptVerdictWrittenAsRunExits(t *testing.T) {
	w, _, data, _ := verifyProject(t, true)
	r := &racyVerifier{t: t}
	w.Verifier = r
	ctx := t.Context()
	for range 2 {
		if _, err := w.WatchMerge(ctx, id1); err != nil {
			t.Fatal(err)
		}
	}
	if status(t, data).Status != ticket.Done {
		t.Fatalf("status %s, record %+v; want the late verdict collected", status(t, data).Status, autoRecord(t, data))
	}
	for _, s := range autoStalls(t, data) {
		if strings.Contains(s.Detail, "verify") {
			t.Fatalf("stalled as lost: %s", s.Detail)
		}
	}
}

// With no free slot the verify waits: nothing is pushed, the wait is logged once, and it starts
// once a slot frees.
func TestAutoAcceptVerifyWaitsForSlot(t *testing.T) {
	w, v, data, origin := verifyProject(t, true)
	v.noSlot = true
	ctx := t.Context()
	before := origin()
	first, err := w.WatchMerge(ctx, id1)
	if err != nil || !strings.Contains(first, "no free slot") {
		t.Fatalf("first pass = %q, %v", first, err)
	}
	if again, err := w.WatchMerge(ctx, id1); err != nil || again != "" {
		t.Fatalf("second pass = %q, %v; want the wait logged once", again, err)
	}
	if origin() != before || status(t, data).Status != ticket.Merging {
		t.Fatal("pushed with no verify")
	}
	v.noSlot = false
	if _, err := w.WatchMerge(ctx, id1); err != nil || v.starts != 1 {
		t.Fatalf("starts %d (%v), want the verify started once a slot freed", v.starts, err)
	}
}
