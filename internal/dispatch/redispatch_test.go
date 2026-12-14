package dispatch_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// deadWorker dispatches job 00001 and kills its worker. It returns the dead worker.
func deadWorker(t *testing.T, e *env) dispatch.Result {
	t.Helper()
	first, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	return first
}

// Revision feedback that never reached a dead worker goes, verbatim, into the next worker's first
// prompt ahead of a waiting answer, once: a later redispatch (or a board restart, which rereads
// .rotor/) doesn't repeat it.
func TestRedispatchHandsOverLostFeedback(t *testing.T) {
	e := newEnv(t)
	deadWorker(t, e)
	feedback := "rotor: revision attempt 1/3.\n\n  TestIt fails:\n\twant 2, got 3\n"
	e.must(ticket.SaveFeedback(e.root, feat1, feedback))
	e.must(ticket.SaveAnswer(e.root, feat1, "Use flock."))

	second, err := e.d.RedispatchJob(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	sent := e.core.Sent(second.Terminal)
	want := "\n\n" + dispatch.LostFeedbackNote + "\n\n" + feedback + "\n\n" + dispatch.WaitingJobAnswerNote + "\n\nUse flock."
	if len(sent) != 1 || !strings.HasSuffix(sent[0], want) {
		t.Fatalf("first prompt = %q, want suffix %q", sent, want)
	}
	if saved, _ := ticket.PendingFeedback(e.root, feat1); saved != "" {
		t.Errorf("feedback still saved: %q", saved)
	}

	// The second worker dies too: its successor doesn't get the feedback again.
	e.must(e.core.Finish(second.Terminal, 1))
	third, err := e.d.RedispatchJob(t.Context(), 1, "")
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
	deadWorker(t, e)
	e.must(ticket.SaveFeedback(e.root, feat1, "Fix it."))
	e.core.Fail("terminal.send", errors.New("boom"))
	if _, err := e.d.RedispatchJob(t.Context(), 1, ""); err == nil {
		t.Fatal("want error")
	}
	if saved, _ := ticket.PendingFeedback(e.root, feat1); saved != "Fix it." {
		t.Errorf("feedback = %q", saved)
	}
}

func TestRedispatchWorktreeGone(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, first.Worktree, "done.txt", "x\n")
	testutil.Git(t, first.Worktree, "add", "done.txt")
	testutil.Git(t, first.Worktree, "commit", "-q", "-m", "work")
	testutil.Git(t, e.root, "worktree", "remove", "--force", first.Worktree)
	e.must(e.core.Finish(first.Terminal, 0))

	res, err := e.d.RedispatchJob(t.Context(), 1, "")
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
	t.Run("ready feature", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.d.RedispatchJob(t.Context(), 1, "x"); err == nil || !strings.Contains(err.Error(), "is ready, not in-progress") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("live worker", func(t *testing.T) {
		e := newEnv(t)
		first, err := e.d.DispatchJob(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.RedispatchJob(t.Context(), 1, "x"); err == nil || !strings.Contains(err.Error(), "still running") {
			t.Fatalf("err = %v", err)
		}
		if term, err := e.core.Get(t.Context(), first.Terminal); err != nil || !term.Live() {
			t.Errorf("live worker touched: %+v, %v", term, err)
		}
	})
	t.Run("live shaping session is no worker", func(t *testing.T) {
		e := newEnv(t)
		deadWorker(t, e)
		shaper, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
			hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelJob: "00001",
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.RedispatchJob(t.Context(), 1, "x"); err != nil {
			t.Fatalf("redispatch beside a shaping session: %v", err)
		}
		if term, err := e.core.Get(t.Context(), shaper.Address); err != nil || !term.Live() {
			t.Errorf("shaping session touched: %+v, %v", term, err)
		}
	})
	t.Run("failure keeps the worktree and the feature", func(t *testing.T) {
		e := newEnv(t)
		first := deadWorker(t, e)
		e.d.Config.Worker.Prompt = "missing.md"
		if _, err := e.d.RedispatchJob(t.Context(), 1, "x"); err == nil || !strings.Contains(err.Error(), "prompt") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Stat(first.Worktree); err != nil {
			t.Errorf("worktree removed by the undo: %v", err)
		}
		if f := e.job(t); f.Status != ticket.InProgress || f.Worker != first.Terminal {
			t.Errorf("feature = %s worker %q", f.Status, f.Worker)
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

// Rotor dies after the new worker got its first prompt but before the job names it and the
// carried-over texts are cleared. The new worker carries on; when it dies too, its successor
// doesn't get the feedback and answer a second time.
func TestRedispatchCrashAfterSendCarriesOverOnce(t *testing.T) {
	e := newEnv(t)
	first := deadWorker(t, e)
	e.must(ticket.SaveFeedback(e.root, feat1, "Fix it."))
	e.must(ticket.SaveAnswer(e.root, feat1, "Use flock."))

	e.core.After("terminal.send", func(hctest.Call) { panic("rotor dies") })
	crash(t, func() { _, _ = e.d.RedispatchJob(t.Context(), 1, "") })
	e.core.After("terminal.send", nil)
	if f := e.job(t); f.Worker != first.Terminal {
		t.Fatalf("feature worker = %q, want still the dead %s", f.Worker, first.Terminal)
	}
	secondTerm, err := e.core.Get(t.Context(), e.plan(t).Name)
	e.must(err)

	e.must(e.core.Finish(secondTerm.Address, 1))
	third, err := e.d.RedispatchJob(t.Context(), 1, "")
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

// Rotor dies after the job names the new worker but before the texts are cleared: the next
// redispatch doesn't hand them on again.
func TestRedispatchCarryoverMarkedForRecordedWorker(t *testing.T) {
	e := newEnv(t)
	first := deadWorker(t, e)
	e.must(ticket.SaveFeedback(e.root, feat1, "Fix it."))
	e.must(ticket.SaveAnswer(e.root, feat1, "Use flock."))
	e.must(ticket.MarkSending(ticket.FeedbackPath(e.root, feat1), first.Terminal))
	e.must(ticket.MarkSending(ticket.AnswerPath(e.root, feat1), first.Terminal))

	res, err := e.d.RedispatchJob(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || strings.Contains(sent[0], "Fix it.") || strings.Contains(sent[0], "Use flock.") {
		t.Errorf("first prompt = %q", sent)
	}
	e.assertNothingCarried(t)
}

// A mark for a terminal that never came up (it isn't in core and isn't the job's worker) means
// the text never went out: the next worker gets it.
func TestRedispatchCarryoverMarkedForUnbootedWorker(t *testing.T) {
	e := newEnv(t)
	deadWorker(t, e)
	e.must(ticket.SaveFeedback(e.root, feat1, "Fix it."))
	e.must(ticket.MarkSending(ticket.FeedbackPath(e.root, feat1), "t99"))

	res, err := e.d.RedispatchJob(t.Context(), 1, "")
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
	deadWorker(t, e)
	e.must(ticket.SaveFeedback(e.root, feat1, "Fix it."))
	e.must(ticket.SaveAnswer(e.root, feat1, "Use flock."))
	// The core keeps refusing the send for the worker's status: SendWhenReady reports busy.
	e.core.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindStatusMismatch, "working, not idle"))
	if _, err := e.d.RedispatchJob(t.Context(), 1, ""); err == nil {
		t.Fatal("want error")
	}
	if fb, _ := ticket.PendingFeedback(e.root, feat1); fb != "Fix it." {
		t.Errorf("feedback = %q", fb)
	}
	if a, _ := ticket.PendingAnswer(e.root, feat1); a != "Use flock." {
		t.Errorf("answer = %q", a)
	}
	for _, p := range []string{ticket.FeedbackPath(e.root, feat1), ticket.AnswerPath(e.root, feat1)} {
		if to, _ := ticket.SendingTo(p); to != "" {
			t.Errorf("%s still marked for %s", p, to)
		}
	}
}

func (e *env) assertNothingCarried(t *testing.T) {
	t.Helper()
	if fb, _ := ticket.PendingFeedback(e.root, feat1); fb != "" {
		t.Errorf("feedback still waiting: %q", fb)
	}
	if a, _ := ticket.PendingAnswer(e.root, feat1); a != "" {
		t.Errorf("answer still waiting: %q", a)
	}
	for _, p := range []string{ticket.FeedbackPath(e.root, feat1), ticket.AnswerPath(e.root, feat1)} {
		if to, _ := ticket.SendingTo(p); to != "" {
			t.Errorf("%s still marked for %s", p, to)
		}
	}
}
