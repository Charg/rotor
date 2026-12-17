package reconcile_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"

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

// limitOnDispatch raises the account hold as its first dispatch runs, as a refused grader does
// mid-pass.
type limitOnDispatch struct {
	*fakeEffects
	root   string
	raised bool
}

func (l *limitOnDispatch) Dispatch(ctx context.Context, id ticket.ID, resume bool) error {
	if !l.raised {
		l.raised = true
		a := limit.Agent{Terminal: "g1", Role: hc.RoleGrader, Job: "00009", Subject: "00009/01", Turn: 1}
		if _, err := limit.Raise(l.root, cost.Refused{Kind: cost.RefusalLimit}, a, limit.Backoff{}, time.Now()); err != nil {
			return err
		}
	}
	return l.fakeEffects.Dispatch(ctx, id, resume)
}

// A hold raised mid-pass holds back what the pass planned without it and hasn't started.
func TestPassLimitedMidPass(t *testing.T) {
	root := t.TempDir()
	writeJob(t, root, 1, ticket.Ready)
	writeJob(t, root, 2, ticket.Ready)
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: hctest.New(), Effects: &limitOnDispatch{fakeEffects: fx, root: root},
		Git: worktrees{root}}
	p := r.Pass(t.Context())
	if got := fx.Calls(); !slices.Equal(got, []string{"dispatch 00001"}) {
		t.Errorf("calls = %q, want only the dispatch already running", got)
	}
	var waits []string
	for _, w := range p.Waiting {
		waits = append(waits, string(w.Kind)+" "+w.ID.String())
	}
	if !slices.Contains(waits, "limited 00002") {
		t.Errorf("waiting = %q", waits)
	}
}
