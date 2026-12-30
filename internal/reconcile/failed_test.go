package reconcile_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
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

// A retry's work the merged PR never had survives the job moving to done and being reaped:
// uncommitted changes keep the job failed and its worktree in place, and once they are committed the
// reap leaves every commit on the backup branch.
func TestFailedPRMergedReapKeepsWork(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "rotor-test")
	t.Setenv("GIT_AUTHOR_EMAIL", "rotor@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "rotor-test")
	t.Setenv("GIT_COMMITTER_EMAIL", "rotor@example.invalid")
	p := newProject(t, 1)
	writeJob(t, p.root, 1, ticket.Ready)
	writeTicket(t, p.root, 1, 1, ticket.Ready)
	if got := done(p.board().Pass(t.Context())); !slices.Equal(got, []string{"dispatch 00001"}) {
		t.Fatalf("dispatch: %q", got)
	}
	f, err := job.Find(p.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	wt, branch := f.Worktree, f.Branch
	commit := func(file string) string {
		t.Helper()
		testutil.WriteFile(t, wt, file, file)
		testutil.Git(t, wt, "add", file)
		testutil.Git(t, wt, "commit", "-q", "-m", file)
		return testutil.Git(t, wt, "rev-parse", "HEAD")
	}
	head := commit("pr.txt")
	commit("retry.txt")
	testutil.WriteFile(t, wt, "wip.txt", "wip.txt")
	if _, _, err := job.Transition(p.root, job.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Rotor,
		Edit: func(f *job.Job) error { f.SetPR(failedPR); return nil }}); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	r := p.board()
	r.Now = func() time.Time { return clock }
	r.Merger = &merge.Watcher{Config: p.cfg, Git: gitx.Git{}, Now: r.Now, GH: &prefixGH{calls: map[string][]string{},
		replies: map[string]map[string]string{p.root: {"pr view " + failedPR: "{\"state\": \"MERGED\", \"headRefOid\": \"" + head + "\"}"}}}}

	for range 2 {
		if got := done(r.Pass(t.Context())); !slices.Equal(got, []string{"watch-failed 00001"}) {
			t.Fatalf("with uncommitted changes: %q", got)
		}
		if s := status(t, p.root, 1); s != ticket.Failed {
			t.Fatalf("status %s with uncommitted changes, want failed", s)
		}
		clock = clock.Add(merge.FailedCheckEvery)
	}
	said := slices.DeleteFunc(detailsOf(t, p.root), func(d string) bool { return !strings.Contains(d, "uncommitted changes") })
	if len(said) != 1 {
		t.Fatalf("events %q, want the hold logged once", said)
	}

	tip := commit("wip.txt")
	for _, want := range []string{"watch-failed 00001", "reap 00001"} {
		if got := done(r.Pass(t.Context())); !slices.Equal(got, []string{want}) {
			t.Fatalf("did %q, want %s", got, want)
		}
	}
	if s := status(t, p.root, 1); s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if _, err := os.Stat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree not reaped: %v", err)
	}
	if got := testutil.Git(t, p.root, "branch", "--list", branch); got != "" {
		t.Fatalf("branch not reaped: %s", got)
	}
	if got := testutil.Git(t, p.root, "rev-parse", "rotor/backup/00001"); got != tip {
		t.Fatalf("backup at %s, want the branch's tip %s", got, tip)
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
