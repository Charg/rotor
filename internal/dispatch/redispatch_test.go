package dispatch_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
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

// Revision feedback that never reached a dead worker goes, verbatim, into the next worker's first
// prompt, once: a later redispatch (or a board restart, which rereads .rotor/) doesn't repeat it.
func TestRedispatchHandsOverLostFeedback(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	feedback := "rotor: revision attempt 1/3.\n\n  TestIt fails:\n\twant 2, got 3\n"
	e.must(ticket.SaveFeedback(e.root, id04, feedback))
	e.must(ticket.SaveAnswer(e.root, id04, "Use flock."))

	second, err := e.d.Redispatch(t.Context(), id04, "")
	if err != nil {
		t.Fatal(err)
	}
	sent := e.core.Sent(second.Terminal)
	want := "\n\n" + dispatch.LostFeedbackNote + "\n\n" + feedback + "\n\n" + dispatch.WaitingAnswerNote + "\n\nUse flock."
	if len(sent) != 1 || !strings.HasSuffix(sent[0], want) {
		t.Fatalf("first prompt = %q, want suffix %q", sent, want)
	}
	if saved, _ := ticket.PendingFeedback(e.root, id04); saved != "" {
		t.Errorf("feedback still saved: %q", saved)
	}

	// The second worker dies too: its successor doesn't get the feedback again.
	e.must(e.core.Finish(second.Terminal, 1))
	third, err := e.d.Redispatch(t.Context(), id04, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(third.Terminal); len(sent) != 1 || strings.Contains(sent[0], dispatch.LostFeedbackNote) {
		t.Errorf("third prompt = %q", sent)
	}
}

// A redispatch that fails keeps the feedback for the next try.
func TestRedispatchFailureKeepsLostFeedback(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	e.must(ticket.SaveFeedback(e.root, id04, "Fix it."))
	e.core.Fail("terminal.send", errors.New("boom"))
	if _, err := e.d.Redispatch(t.Context(), id04, ""); err == nil {
		t.Fatal("want error")
	}
	if saved, _ := ticket.PendingFeedback(e.root, id04); saved != "Fix it." {
		t.Errorf("feedback = %q", saved)
	}
}

// A fresh dispatch (a failed ticket reset to ready) starts over: stale feedback is dropped, not
// handed to a later redispatch.
func TestDispatchDropsStaleFeedback(t *testing.T) {
	e := newEnv(t)
	e.must(ticket.SaveFeedback(e.root, id04, "From an earlier run."))
	res, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || strings.Contains(sent[0], "From an earlier run.") {
		t.Errorf("first prompt = %q", sent)
	}
	if saved, _ := ticket.PendingFeedback(e.root, id04); saved != "" {
		t.Errorf("feedback still saved: %q", saved)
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

// crash runs fn and recovers the panic a test hook throws to stop rotor mid-step. It fails t unless
// fn panicked.
func crash(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("no crash")
		}
	}()
	fn()
}

// Rotor dies after the new worker got its first prompt but before the ticket names it and the
// carried-over texts are cleared. The new worker carries on; when it dies too, its successor
// doesn't get the feedback and answer a second time.
func TestRedispatchCrashAfterSendCarriesOverOnce(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	e.must(ticket.SaveFeedback(e.root, id04, "Fix it."))
	e.must(ticket.SaveAnswer(e.root, id04, "Use flock."))

	e.core.After("terminal.send", func(hctest.Call) { panic("rotor dies") })
	crash(t, func() { _, _ = e.d.Redispatch(t.Context(), id04, "") })
	e.core.After("terminal.send", nil)
	second := dispatch.PlanFor(e.d.Config, e.ticket(t)).Name
	if tk := e.ticket(t); tk.Worker != first.Terminal {
		t.Fatalf("ticket worker = %q, want still the dead %s", tk.Worker, first.Terminal)
	}
	secondTerm, err := e.core.Get(t.Context(), second)
	e.must(err)

	e.must(e.core.Finish(secondTerm.Address, 1))
	third, err := e.d.Redispatch(t.Context(), id04, "")
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(e.core.Sent(secondTerm.Address), "") + strings.Join(e.core.Sent(third.Terminal), "")
	if n := strings.Count(all, "Fix it."); n != 1 {
		t.Errorf("feedback sent %d times", n)
	}
	if n := strings.Count(all, "Use flock."); n != 1 {
		t.Errorf("answer sent %d times", n)
	}
	e.assertNothingCarried(t)
}

// Rotor dies after the ticket names the new worker but before the texts are cleared: the next
// redispatch doesn't hand them on again.
func TestRedispatchCarryoverMarkedForRecordedWorker(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	e.must(ticket.SaveFeedback(e.root, id04, "Fix it."))
	e.must(ticket.SaveAnswer(e.root, id04, "Use flock."))
	e.must(ticket.MarkSending(ticket.FeedbackPath(e.root, id04), first.Terminal))
	e.must(ticket.MarkSending(ticket.AnswerPath(e.root, id04), first.Terminal))

	res, err := e.d.Redispatch(t.Context(), id04, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || strings.Contains(sent[0], "Fix it.") || strings.Contains(sent[0], "Use flock.") {
		t.Errorf("first prompt = %q", sent)
	}
	e.assertNothingCarried(t)
}

// A mark for a terminal that never came up (it isn't in core and isn't the ticket's worker) means
// the text never went out: the next worker gets it.
func TestRedispatchCarryoverMarkedForUnbootedWorker(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	e.must(ticket.SaveFeedback(e.root, id04, "Fix it."))
	e.must(ticket.MarkSending(ticket.FeedbackPath(e.root, id04), "t99"))

	res, err := e.d.Redispatch(t.Context(), id04, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || !strings.HasSuffix(sent[0], dispatch.LostFeedbackNote+"\n\nFix it.") {
		t.Errorf("first prompt = %q", sent)
	}
	e.assertNothingCarried(t)
}

// A send refused as busy undoes the redispatch and keeps the texts, unmarked, for the next try.
func TestRedispatchBusyKeepsCarryover(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	e.must(ticket.SaveFeedback(e.root, id04, "Fix it."))
	e.must(ticket.SaveAnswer(e.root, id04, "Use flock."))
	// The core keeps refusing the send for the worker's status: SendWhenReady reports busy.
	e.core.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindStatusMismatch, "working, not idle"))
	if _, err := e.d.Redispatch(t.Context(), id04, ""); err == nil {
		t.Fatal("want error")
	}
	if fb, _ := ticket.PendingFeedback(e.root, id04); fb != "Fix it." {
		t.Errorf("feedback = %q", fb)
	}
	if a, _ := ticket.PendingAnswer(e.root, id04); a != "Use flock." {
		t.Errorf("answer = %q", a)
	}
	for _, p := range []string{ticket.FeedbackPath(e.root, id04), ticket.AnswerPath(e.root, id04)} {
		if to, _ := ticket.SendingTo(p); to != "" {
			t.Errorf("%s still marked for %s", p, to)
		}
	}
}

func (e *env) assertNothingCarried(t *testing.T) {
	t.Helper()
	if fb, _ := ticket.PendingFeedback(e.root, id04); fb != "" {
		t.Errorf("feedback still waiting: %q", fb)
	}
	if a, _ := ticket.PendingAnswer(e.root, id04); a != "" {
		t.Errorf("answer still waiting: %q", a)
	}
	for _, p := range []string{ticket.FeedbackPath(e.root, id04), ticket.AnswerPath(e.root, id04)} {
		if to, _ := ticket.SendingTo(p); to != "" {
			t.Errorf("%s still marked for %s", p, to)
		}
	}
}
