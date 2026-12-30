package reconcile_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const (
	failedPR     = "https://github.com/o/r/pull/9"
	failedPRLine = "pr: \"" + failedPR + "\""
)

// A failed job whose PR was merged by hand is done after a pass, and a later one dispatches the job
// it blocked. Failed jobs without a PR, or whose PR is still open, stay failed; the open one's PR
// isn't read again before its interval is over.
func TestFailedPRMergedUnblocks(t *testing.T) {
	const openPRURL = "https://github.com/o/r/pull/10"
	root := testutil.GitRepo(t)
	writeJob(t, root, 1, ticket.Failed, failedPRLine)
	writeTicket(t, root, 1, 1, ticket.Done)
	writeJob(t, root, 2, ticket.Ready, "blocked_by: [\"00001\"]")
	writeTicket(t, root, 2, 1, ticket.Ready)
	writeJob(t, root, 3, ticket.Failed)
	writeJob(t, root, 4, ticket.Failed, "pr: \""+openPRURL+"\"")
	gh := &prefixGH{calls: map[string][]string{}, replies: map[string]map[string]string{root: {
		"pr view " + failedPR + " --json":  "{\"state\": \"MERGED\"}",
		"pr view " + openPRURL + " --json": openPR("h1"),
	}}}
	clock := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)
	fx := &fakeEffects{}
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: hctest.New(), Effects: fx, Git: worktrees{root},
		Now:    func() time.Time { return clock },
		Merger: &merge.Watcher{Config: newConfig(root, 3), Git: gitx.Git{}, GH: gh, Now: func() time.Time { return clock }}}
	pass := func() reconcile.Pass {
		t.Helper()
		p := r.Pass(t.Context())
		if p.Err != nil {
			t.Fatal(p.Err)
		}
		for _, o := range p.Done {
			if o.Err != nil {
				t.Fatalf("%s: %v", o.Action, o.Err)
			}
		}
		return p
	}

	p := pass()
	if s := status(t, root, 1); s != ticket.Done {
		t.Fatalf("00001 is %s, want done", s)
	}
	if got := detailsOf(t, root); !slices.Equal(got, []string{"00001 PR merged outside rotor: " + failedPR}) {
		t.Fatalf("events = %q", got)
	}
	if got := fx.Calls(); len(got) != 0 {
		t.Fatalf("calls = %q before 00001 was done", got)
	}
	if want := clock.Add(merge.FailedCheckEvery); !p.Wake.Equal(want) {
		t.Fatalf("wake = %v, want 00004's next check at %v", p.Wake, want)
	}

	pass()
	if got := fx.Calls(); !slices.Equal(got, []string{"dispatch 00002"}) {
		t.Fatalf("calls = %q, want 00002 dispatched", got)
	}
	if status(t, root, 3) != ticket.Failed || status(t, root, 4) != ticket.Failed {
		t.Fatal("a job without a merged PR left failed")
	}
	if n := gh.count(root, "pr view "+openPRURL); n != 1 {
		t.Fatalf("the open PR was read %d times within its interval", n)
	}
	clock = clock.Add(merge.FailedCheckEvery)
	pass()
	if n := gh.count(root, "pr view "+openPRURL); n != 2 {
		t.Fatalf("the open PR was read %d times once due again, want 2", n)
	}
}

// failedHook reports each failed-PR check.
type failedHook struct {
	hook
	checked chan ticket.ID
}

func (h *failedHook) WatchFailed(_ context.Context, id ticket.ID) (string, error) {
	h.checked <- id
	return "", nil
}

// Run wakes a pass when a failed job's check comes due, with nothing written and the resync far off.
func TestRunWakesForFailedCheck(t *testing.T) {
	root := testutil.GitRepo(t)
	writeJob(t, root, 1, ticket.Failed, failedPRLine)
	due := time.Now().Add(1500 * time.Millisecond)
	rec, err := json.Marshal(merge.FailedRecord{PR: failedPR, CheckedAt: due.Add(-merge.FailedCheckEvery)})
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, "state/failed-pr/00001-00.json", string(rec))
	watch := &failedHook{checked: make(chan ticket.ID, 64)}
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{root},
		Merger: watch, Resync: time.Hour, Debounce: time.Millisecond}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); r.Run(ctx, func(reconcile.Pass) {}) }()
	defer func() { cancel(); <-ended }()
	select {
	case got := <-watch.checked:
		if got != id(1) || time.Now().Before(due) {
			t.Fatalf("checked %s at %v, due %v", got, time.Now(), due)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no pass ran when the check came due")
	}
}
