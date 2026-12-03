package reconcile_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// A pass writes its decision to last.json; an unchanged pass leaves the file alone until the
// heartbeat; a restarted reconciler reads it back, so a hold keeps when it started.
func TestPassRecordsDecision(t *testing.T) {
	root := t.TempDir()
	writeFeature(t, root, 1, ticket.InProgress)
	writeFeature(t, root, 2, ticket.Ready)
	clock := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)
	newReconciler := func() *reconcile.Reconciler {
		return &reconcile.Reconciler{Config: newConfig(root, 1), Core: hctest.New(), Effects: &fakeEffects{},
			Git: worktrees{root}, Now: func() time.Time { return clock }}
	}
	r := newReconciler()

	if rec, err := reconcile.LoadRecord(root); rec != nil || err != nil {
		t.Fatalf("before any pass: %+v, %v", rec, err)
	}
	p := r.Pass(t.Context())
	if p.Err != nil || p.RecordErr != nil {
		t.Fatalf("pass: %v / %v", p.Err, p.RecordErr)
	}
	rec, err := reconcile.LoadRecord(root)
	if err != nil || rec == nil {
		t.Fatalf("LoadRecord = %+v, %v", rec, err)
	}
	w, ok := rec.Wait(id(2))
	if !ok || w.Kind != reconcile.WaitMaxWorkers || !w.Since.Equal(clock) || !rec.At.Equal(clock) || !rec.Checked.Equal(clock) {
		t.Errorf("record = %+v", rec)
	}
	if !slices.Equal(rec.Next, []string{"redispatch 00001 (no worker)"}) {
		t.Errorf("next = %q", rec.Next)
	}
	if len(p.Waiting) != 1 || !p.Waiting[0].Since.Equal(clock) {
		t.Errorf("pass waiting = %+v, want Since filled in", p.Waiting)
	}

	// An unchanged pass doesn't rewrite the file.
	path := reconcile.RecordPath(root)
	old := clock.Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Second)
	r.Pass(t.Context())
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("unchanged pass rewrote the record: %v %v", fi.ModTime(), err)
	}
	// Past the heartbeat it does, keeping At and moving Checked.
	clock = clock.Add(reconcile.RecordHeartbeat)
	r.Pass(t.Context())
	rec, _ = reconcile.LoadRecord(root)
	if !rec.At.Equal(clock.Add(-10*time.Second-reconcile.RecordHeartbeat)) || !rec.Checked.Equal(clock) {
		t.Errorf("heartbeat: at %v checked %v", rec.At, rec.Checked)
	}

	// A restart reads the hold back: it keeps its Since.
	clock = clock.Add(time.Minute)
	r = newReconciler()
	p = r.Pass(t.Context())
	if len(p.Waiting) != 1 || !p.Waiting[0].Since.Equal(time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("after restart: waiting = %+v", p.Waiting)
	}

	// A change rewrites it: feature 1 is done, so 00002 isn't held any more.
	writeFeature(t, root, 1, ticket.Done)
	clock = clock.Add(time.Second)
	r.Pass(t.Context())
	rec, _ = reconcile.LoadRecord(root)
	if _, held := rec.Wait(id(2)); held || !rec.At.Equal(clock) {
		t.Errorf("after change: %+v", rec)
	}
}

func TestLoadRecordCorrupt(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, ".rotor/reconcile/last.json", "{not json")
	if rec, err := reconcile.LoadRecord(root); rec != nil || err == nil {
		t.Errorf("LoadRecord = %+v, %v; want an error", rec, err)
	}
}
