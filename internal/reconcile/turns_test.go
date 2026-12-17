package reconcile_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// A worker whose turn ended on the account's usage limit raises the hold in the pass that sees it
// idle, before anything is planned: the ready job beside it waits as limited. A restarted board
// doesn't check the same turn again or log a second raise.
func TestPassRaisesHoldForRefusedWorker(t *testing.T) {
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	root := t.TempDir()
	core := hctest.New()
	w, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{hc.StatusWorking, hc.StatusIdle} {
		if err := core.SetStatus(w.Address, &hc.Status{State: st}); err != nil {
			t.Fatal(err)
		}
	}
	writeJob(t, root, 1, ticket.InProgress, "worker: "+w.Address)
	writeJob(t, root, 2, ticket.Ready)
	testutil.WriteFile(t, root, "state/workers/00001.json", `{"terminal": "`+w.Address+`", "session": "s1"}`)
	fixture, err := os.ReadFile("../cost/testdata/refusal-limit.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, claude, "projects/-wt-00001/s1.jsonl", string(fixture))

	fx := &fakeEffects{}
	board := func() *reconcile.Reconciler {
		return &reconcile.Reconciler{Config: newConfig(root, 3), Core: core, Effects: fx, Git: worktrees{root}}
	}
	p := board().Pass(t.Context())
	if got := fx.Calls(); len(got) != 0 {
		t.Errorf("calls = %q, want none under the hold", got)
	}
	var waits []string
	for _, wt := range p.Waiting {
		waits = append(waits, string(wt.Kind)+" "+wt.ID.String())
	}
	if !slices.Equal(waits, []string{"limited 00002"}) {
		t.Errorf("waiting = %q", waits)
	}
	s, err := limit.Read(root)
	if err != nil || !s.Up() || len(s.Interrupted) != 1 || s.Interrupted[0].Terminal != w.Address || s.Interrupted[0].Session != "s1" {
		t.Fatalf("hold = %+v, %v", s, err)
	}
	count := func() int {
		evs, _ := events.Read(root)
		n := 0
		for _, e := range evs {
			if _, ok := limit.ParseEscalation(e.Detail); ok {
				n++
			}
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("%d raises told mgmt, want 1", n)
	}
	board().Pass(t.Context())
	if n := count(); n != 1 {
		t.Errorf("after a restart, %d raises told mgmt, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(root, limit.TurnsFile)); err != nil {
		t.Errorf("turns not recorded: %v", err)
	}
}
