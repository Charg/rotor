package hctest_test

import (
	"context"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
)

func next(t *testing.T, s hc.Stream) hc.Event {
	t.Helper()
	select {
	case ev := <-s.Events():
		return ev
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	panic("unreachable")
}

func TestFakeLifecycle(t *testing.T) {
	f := hctest.New()
	ctx := t.Context()
	proj := map[string]string{"rotor.project": "home"}
	s := f.Subscribe(ctx, hc.SubscribeParams{Labels: proj})
	if ev := next(t, s); ev.Kind != hc.EventSnapshot || len(ev.Terminals) != 0 {
		t.Fatalf("snapshot = %+v", ev)
	}

	other, _ := f.Run(ctx, hc.RunParams{Argv: []string{"sh"}})
	w, err := f.Run(ctx, hc.RunParams{Argv: []string{"claude"}, Name: "home-00001-01", Labels: map[string]string{
		"rotor.project": "home", "rotor.role": "worker",
	}})
	if err != nil || w.Address != "t2" || other.Address != "t1" || w.LiveState().Phase != hc.PhaseBooting {
		t.Fatalf("run = %+v %v", w, err)
	}
	if ev := next(t, s); ev.Kind != hc.EventCreated || ev.Terminal != "t2" {
		t.Fatalf("created = %+v (unlabelled terminal leaked?)", ev)
	}
	if _, err := f.Run(ctx, hc.RunParams{Name: "home-00001-01"}); !hc.IsKind(err, hc.KindNameTaken) {
		t.Fatalf("duplicate name err = %v", err)
	}

	_ = f.SetStatus("home-00001-01", &hc.Status{State: "blocked", Kind: "permission", Msg: "trust this folder"})
	if ev := next(t, s); ev.Kind != hc.EventStatus || ev.Status.Kind != "permission" {
		t.Fatalf("status = %+v", ev)
	}
	if _, err := f.Send(ctx, hc.SendParams{Terminal: "t2", Text: "hi"}); !hc.IsKind(err, hc.KindBlocked) {
		t.Fatalf("send while blocked err = %v", err)
	}
	_ = f.SetStatus("t2", &hc.Status{State: "idle"})
	next(t, s)
	if _, err := f.Send(ctx, hc.SendParams{Terminal: "t2", Text: "go", If: "working"}); !hc.IsKind(err, hc.KindStatusMismatch) {
		t.Fatalf("send if-mismatch err = %v", err)
	}
	if _, err := f.Send(ctx, hc.SendParams{Terminal: "t2", Text: "go", If: "done"}); !hc.IsKind(err, hc.KindInvalidParams) {
		t.Fatalf("send if done err = %v", err)
	}
	if _, err := f.Send(ctx, hc.SendParams{Terminal: "t2", Text: "go", If: "idle"}); err != nil {
		t.Fatal(err)
	}
	if got := f.Sent("t2"); len(got) != 1 || got[0] != "go" {
		t.Fatalf("sent = %v", got)
	}

	_ = f.SetStatus("t2", &hc.Status{State: "working"})
	next(t, s)
	if r, _ := f.Wait(ctx, hc.WaitParams{Terminal: "t2"}); r.Ended || r.Reason != hc.WaitTimeout {
		t.Fatalf("wait while working = %+v", r)
	}
	_ = f.SetStatus("t2", &hc.Status{State: "done"})
	if ev := next(t, s); ev.Kind != hc.EventStatus {
		t.Fatalf("got %+v", ev)
	}
	if ev := next(t, s); ev.Kind != hc.EventTurn || ev.Turn != 1 {
		t.Fatalf("turn = %+v", ev)
	}
	if r, _ := f.Wait(ctx, hc.WaitParams{Terminal: "t2"}); !r.Ended || r.Reason != hc.WaitStatus || r.Turn != 1 {
		t.Fatalf("wait when done = %+v", r)
	}

	got, _ := hc.ListByLabels(ctx, f, proj, false)
	if len(got) != 1 || got[0].Address != "t2" {
		t.Fatalf("list = %+v", got)
	}
	// A label change that drops the match is still delivered, then the terminal is out of view.
	_, _ = f.Label(ctx, "t2", map[string]string{"rotor.project": ""})
	if ev := next(t, s); ev.Kind != hc.EventLabels || ev.Labels["rotor.project"] != "" {
		t.Fatalf("labels = %+v", ev)
	}
	_, _ = f.Label(ctx, "t2", map[string]string{"rotor.project": "home"})
	next(t, s)

	if err := f.Remove(ctx, "t2"); !hc.IsKind(err, hc.KindLive) {
		t.Fatalf("rm live err = %v", err)
	}
	k, _ := f.Kill(ctx, "t2")
	if ls := k.LiveState(); ls.Phase != hc.PhaseExited || ls.Reason != "killed" {
		t.Fatalf("kill = %+v", ls)
	}
	if ev := next(t, s); ev.Kind != hc.EventFinished {
		t.Fatalf("finished = %+v", ev)
	}
	if _, err := f.Send(ctx, hc.SendParams{Terminal: "t2", Text: "x"}); !hc.IsKind(err, hc.KindFinished) {
		t.Fatalf("send finished err = %v", err)
	}
	if err := f.Remove(ctx, "t2"); err != nil {
		t.Fatal(err)
	}
	if ev := next(t, s); ev.Kind != hc.EventRemoved {
		t.Fatalf("removed = %+v", ev)
	}
	if _, err := f.Get(ctx, "t2"); !hc.IsKind(err, hc.KindNotFound) {
		t.Fatalf("get removed err = %v", err)
	}
}

func TestFakeRestartMissedAndHooks(t *testing.T) {
	f := hctest.New()
	ctx, cancel := context.WithCancel(t.Context())
	s := f.Subscribe(ctx, hc.SubscribeParams{})
	next(t, s)

	f.After("terminal.run", func(c hctest.Call) {
		p := c.Params.(hc.RunParams)
		ts, _ := f.List(context.Background(), hc.ListParams{Labels: p.Labels})
		_ = f.SetStatus(ts[len(ts)-1].Address, &hc.Status{State: "blocked", Kind: "permission", Msg: "trust this folder"})
	})
	term, _ := f.Run(ctx, hc.RunParams{Labels: map[string]string{"k": "v"}})
	next(t, s) // created
	next(t, s) // status
	got, _ := f.Get(ctx, term.Address)
	if !got.LiveState().TrustPrompt() {
		t.Fatalf("After hook didn't run: %+v", got.LiveState())
	}

	f.Restart()
	if ev := next(t, s); ev.Kind != hc.EventDisconnected {
		t.Fatalf("restart = %+v", ev)
	}
	if ev := next(t, s); ev.Kind != hc.EventSnapshot || !ev.Reconnect || ev.Seq != 0 || len(ev.Terminals) != 1 {
		t.Fatalf("resync = %+v", ev)
	}
	f.Missed()
	if ev := next(t, s); ev.Kind != hc.EventSnapshot || !ev.Missed {
		t.Fatalf("missed = %+v", ev)
	}
	f.Fail("terminal.get", hctest.ErrorKind("terminal.get", hc.KindUnavailable, "down"))
	if _, err := f.Get(ctx, term.Address); !hc.IsKind(err, hc.KindUnavailable) {
		t.Fatalf("scripted failure = %v", err)
	}

	cancel()
	for range s.Events() {
		// closed once ctx is done
	}
}
