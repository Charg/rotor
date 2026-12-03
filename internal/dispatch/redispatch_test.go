package dispatch_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestRedispatch(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	// The worker commits something and leaves work in progress, then dies.
	testutil.WriteFile(t, first.Worktree, "wip.txt", "half done\n")
	e.must(e.core.Finish(first.Terminal, 1))

	res, err := e.d.Redispatch(t.Context(), id04, "worker exited 1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Terminal == "" || res.Terminal == first.Terminal || res.Branch != first.Branch || res.Worktree != first.Worktree {
		t.Fatalf("redispatch = %+v, first %+v", res, first)
	}
	// Same worktree, untouched: the new worker carries on from what the old one left.
	if b, err := os.ReadFile(filepath.Join(res.Worktree, "wip.txt")); err != nil || string(b) != "half done\n" {
		t.Errorf("work in progress lost: %q, %v", b, err)
	}
	// The dead worker and its tab are gone; the new one has a tab of its own.
	if _, err := e.core.Get(t.Context(), first.Terminal); !hc.IsKind(err, hc.KindNotFound) {
		t.Errorf("dead worker still there: %v", err)
	}
	if _, _, ok := e.app.Layout().Tab(first.TabID); ok {
		t.Errorf("dead worker's tab %s still open", first.TabID)
	}
	if _, _, ok := e.app.Layout().Tab(res.TabID); !ok {
		t.Errorf("new tab %s not open", res.TabID)
	}
	if rec, err := dispatch.LoadRecord(e.root, id04); err != nil || rec.Terminal != res.Terminal || rec.Tab != res.TabID {
		t.Errorf("worker record = %+v, %v; want the new worker %s in %s", rec, err, res.Terminal, res.TabID)
	}
	tk := e.ticket(t)
	if tk.Status != ticket.InProgress || tk.Worker != res.Terminal || tk.Branch != first.Branch {
		t.Errorf("ticket = %s worker %q branch %q", tk.Status, tk.Worker, tk.Branch)
	}
	evs, _ := events.Read(e.root)
	last := evs[len(evs)-1]
	if last.From != "in-progress" || last.To != "in-progress" || last.Actor != "rotor" ||
		!strings.HasPrefix(last.Detail, "redispatch: worker exited 1; worker "+res.Terminal) {
		t.Errorf("last event = %+v", last)
	}
}

func TestRedispatchHandsOverWaitingAnswer(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	e.must(ticket.SaveAnswer(e.root, id04, "Use flock."))

	res, err := e.d.Redispatch(t.Context(), id04, "")
	if err != nil {
		t.Fatal(err)
	}
	sent := e.core.Sent(res.Terminal)
	if len(sent) != 1 || !strings.HasSuffix(sent[0], dispatch.WaitingAnswerNote+"\n\nUse flock.") {
		t.Errorf("first prompt = %q", sent)
	}
	if waiting, _ := ticket.PendingAnswer(e.root, id04); waiting != "" {
		t.Errorf("answer still waiting: %q", waiting)
	}
}

func TestRedispatchWorktreeGone(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, first.Worktree, "done.txt", "x\n")
	testutil.Git(t, first.Worktree, "add", "done.txt")
	testutil.Git(t, first.Worktree, "commit", "-q", "-m", "work")
	testutil.Git(t, e.root, "worktree", "remove", "--force", first.Worktree)
	e.must(e.core.Finish(first.Terminal, 0))

	res, err := e.d.Redispatch(t.Context(), id04, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, res.Worktree, "branch", "--show-current"); got != first.Branch {
		t.Errorf("worktree on %q, want %q", got, first.Branch)
	}
	if _, err := os.Stat(filepath.Join(res.Worktree, "done.txt")); err != nil {
		t.Errorf("branch's commits missing: %v", err)
	}
}

func TestRedispatchRefuses(t *testing.T) {
	t.Run("ready ticket", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.d.Redispatch(t.Context(), id04, "x"); err == nil || !strings.Contains(err.Error(), "is ready, not in-progress") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("live worker", func(t *testing.T) {
		e := newEnv(t)
		first, err := e.d.Dispatch(t.Context(), id04)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Redispatch(t.Context(), id04, "x"); err == nil || !strings.Contains(err.Error(), "still running") {
			t.Fatalf("err = %v", err)
		}
		if term, err := e.core.Get(t.Context(), first.Terminal); err != nil || !term.Live() {
			t.Errorf("live worker touched: %+v, %v", term, err)
		}
	})
	t.Run("failure keeps the worktree and the ticket", func(t *testing.T) {
		e := newEnv(t)
		first, err := e.d.Dispatch(t.Context(), id04)
		if err != nil {
			t.Fatal(err)
		}
		e.must(e.core.Finish(first.Terminal, 1))
		e.d.Config.Worker.Prompt = "missing.md"
		if _, err := e.d.Redispatch(t.Context(), id04, "x"); err == nil || !strings.Contains(err.Error(), "prompt") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Stat(first.Worktree); err != nil {
			t.Errorf("worktree removed by the undo: %v", err)
		}
		if tk := e.ticket(t); tk.Status != ticket.InProgress || tk.Worker != first.Terminal {
			t.Errorf("ticket = %s worker %q", tk.Status, tk.Worker)
		}
	})
}
