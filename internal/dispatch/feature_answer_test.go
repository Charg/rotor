package dispatch_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/ticket"
)

// deadFeatureWorker dispatches feature 00001, parks an answer for it as a busy or gone worker's
// answer is parked, and kills the worker. It returns the dead worker's address.
func deadFeatureWorker(t *testing.T, e *env) string {
	t.Helper()
	first, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	e.must(ticket.SaveAnswer(e.root, feat1, "Use flock."))
	e.must(e.core.Finish(first.Terminal, 1))
	return first.Terminal
}

func assertFeatureAnswerGone(t *testing.T, root string) {
	t.Helper()
	if a, _ := ticket.PendingAnswer(root, feat1); a != "" {
		t.Errorf("answer still waiting: %q", a)
	}
	if to, _ := ticket.SendingTo(ticket.AnswerPath(root, feat1)); to != "" {
		t.Errorf("answer still marked for %s", to)
	}
}

// A feature's answer its dead worker never got goes into the next worker's first prompt, once.
func TestRedispatchFeatureHandsOverWaitingAnswer(t *testing.T) {
	e := newFeatureEnv(t)
	deadFeatureWorker(t, e)

	res, err := e.d.RedispatchFeature(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 ||
		!strings.HasSuffix(sent[0], dispatch.WaitingFeatureAnswerNote+"\n\nUse flock.") {
		t.Errorf("first prompt = %q", sent)
	}
	assertFeatureAnswerGone(t, e.root)

	e.must(e.core.Finish(res.Terminal, 1))
	again, err := e.d.RedispatchFeature(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(again.Terminal); len(sent) != 1 || strings.Contains(sent[0], "Use flock.") {
		t.Errorf("answer handed over twice: %q", sent)
	}
}

// Rotor dies after the new worker got its first prompt, before the feature names it and the answer
// is cleared: when that worker dies too, its successor doesn't get the answer a second time.
func TestRedispatchFeatureCrashAfterSendCarriesOverOnce(t *testing.T) {
	e := newFeatureEnv(t)
	dead := deadFeatureWorker(t, e)

	e.core.After("terminal.send", func(hctest.Call) { panic("rotor dies") })
	crash(t, func() { _, _ = e.d.RedispatchFeature(t.Context(), 1, "") })
	e.core.After("terminal.send", nil)
	if f := e.feature(t); f.Worker != dead {
		t.Fatalf("feature worker = %q, want still the dead %s", f.Worker, dead)
	}
	second, err := e.core.Get(t.Context(), dispatch.FeaturePlanFor(e.d.Config, e.feature(t)).Name)
	e.must(err)

	e.must(e.core.Finish(second.Address, 1))
	third, err := e.d.RedispatchFeature(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(e.core.Sent(second.Address), "") + strings.Join(e.core.Sent(third.Terminal), "")
	if n := strings.Count(all, "Use flock."); n != 1 {
		t.Errorf("answer sent %d times", n)
	}
	assertFeatureAnswerGone(t, e.root)
}

// A failed redispatch keeps the answer, unmarked, for the next try.
func TestRedispatchFeatureFailureKeepsAnswer(t *testing.T) {
	e := newFeatureEnv(t)
	deadFeatureWorker(t, e)
	e.core.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindStatusMismatch, "working, not idle"))
	if _, err := e.d.RedispatchFeature(t.Context(), 1, ""); err == nil {
		t.Fatal("want error")
	}
	if a, _ := ticket.PendingAnswer(e.root, feat1); a != "Use flock." {
		t.Errorf("answer = %q", a)
	}
	if to, _ := ticket.SendingTo(ticket.AnswerPath(e.root, feat1)); to != "" {
		t.Errorf("answer still marked for %s", to)
	}
	if f := e.feature(t); f.Status != ticket.InProgress {
		t.Errorf("feature %s", f.Status)
	}
}
