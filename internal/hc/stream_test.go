package hc_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
)

func next(t *testing.T, s hc.Stream) hc.Event {
	t.Helper()
	select {
	case ev, ok := <-s.Events():
		if !ok {
			t.Fatal("stream closed")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	panic("unreachable")
}

func accept(t *testing.T, srv *hctest.Server) *hctest.SubConn {
	t.Helper()
	select {
	case c := <-srv.Subscriptions():
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a subscription")
	}
	panic("unreachable")
}

func fastClient(path string) *hc.Client {
	c := hc.New(path)
	c.Backoff = hc.Backoff{Min: 5 * time.Millisecond, Max: 20 * time.Millisecond}
	return c
}

func TestSubscribeSnapshotEventsHeartbeat(t *testing.T) {
	srv := hctest.NewServer(t)
	srv.Result("events.subscribe", map[string]any{"channel": nil, "seq": 7, "terminals": []any{
		map[string]any{"address": "t1", "state": "live", "labels": map[string]string{"rotor.project": "home"},
			"status": map[string]any{"state": "idle", "app": "claude-code"}, "reported": true, "turn": 2},
	}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := fastClient(srv.Path).Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{"rotor.project": "home"}})
	sub := accept(t, srv)
	if got := string(sub.Params); got != `{"labels":{"rotor.project":"home"}}` {
		t.Errorf("subscribe params = %s", got)
	}

	snap := next(t, s)
	if snap.Kind != hc.EventSnapshot || snap.Reconnect || snap.Seq != 7 || len(snap.Terminals) != 1 ||
		snap.Terminals[0].LiveState().Phase != hc.PhaseIdle {
		t.Fatalf("snapshot = %+v", snap)
	}

	exit := 7
	_ = sub.Event(7, "t1", "status", map[string]any{"status": map[string]any{"state": "working"}}) // already in the snapshot
	_ = sub.Event(8, "t1", "status", map[string]any{
		"records": map[string]any{}, "reported": true,
		"status": map[string]any{"app": "claude-code", "kind": "question", "msg": "red or blue?", "state": "blocked"},
	})
	_ = sub.Event(9, "t1", "turn", map[string]any{"state": "done", "turn": 3})
	_ = sub.Event(10, "t1", "labels", map[string]any{"labels": map[string]string{"rotor.project": "home", "x": "y"}})
	_ = sub.Event(11, "t1", "title", map[string]any{"title": "Fix it"})
	_ = sub.Event(12, "t1", "foreground", map[string]any{"name": "sh", "pid": 1})
	_ = sub.Heartbeat(12)
	_ = sub.Event(13, "t1", "finished", map[string]any{"exit_code": exit, "finished_ms": 5, "reason": "exited", "signal": nil})
	_ = sub.Event(14, "t2", "created", map[string]any{"address": "t2", "state": "live", "name": "w"})
	_ = sub.Event(15, "t2", "removed", map[string]any{})

	var m hc.Mirror
	m.Apply(snap)
	ev := next(t, s)
	if ev.Kind != hc.EventStatus || ev.Seq != 8 || ev.Status.Kind != "question" || !ev.Reported {
		t.Fatalf("status event = %+v", ev)
	}
	m.Apply(ev)
	if ls := m.Terminals["t1"].LiveState(); ls.Phase != hc.PhaseBlocked || ls.Kind != "question" || ls.Msg != "red or blue?" {
		t.Fatalf("mirror state = %+v", ls)
	}
	ev = next(t, s)
	if ev.Kind != hc.EventTurn || ev.Turn != 3 || ev.TurnState != "done" {
		t.Fatalf("turn event = %+v", ev)
	}
	m.Apply(ev)
	ev = next(t, s)
	if ev.Kind != hc.EventLabels || ev.Labels["x"] != "y" {
		t.Fatalf("labels event = %+v", ev)
	}
	m.Apply(ev)
	for _, want := range []hc.EventKind{hc.EventTitle, hc.EventForeground, hc.EventHeartbeat} {
		ev = next(t, s)
		if ev.Kind != want {
			t.Fatalf("got %s, want %s", ev.Kind, want)
		}
		m.Apply(ev)
	}
	ev = next(t, s)
	if ev.Kind != hc.EventFinished || ev.ExitCode == nil || *ev.ExitCode != 7 || ev.Reason != "exited" {
		t.Fatalf("finished event = %+v", ev)
	}
	m.Apply(ev)
	created := next(t, s)
	if created.Kind != hc.EventCreated || created.Created == nil || created.Created.Name != "w" {
		t.Fatalf("created event = %+v", created)
	}
	m.Apply(created)
	if _, ok := m.Terminals["t2"]; !ok {
		t.Fatal("mirror lacks created terminal")
	}
	m.Apply(next(t, s))
	if _, ok := m.Terminals["t2"]; ok {
		t.Fatal("mirror kept removed terminal")
	}

	t1 := m.Terminals["t1"]
	if t1.Turn != 3 || t1.Title != "Fix it" || t1.Labels["x"] != "y" || t1.LiveState().Phase != hc.PhaseExited ||
		*t1.LiveState().ExitCode != 7 || m.Seq != 15 {
		t.Fatalf("mirror t1 = %+v seq %d", t1, m.Seq)
	}
}

func TestSubscribeReconnectsWithResyncFlag(t *testing.T) {
	srv := hctest.NewServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := fastClient(srv.Path).Subscribe(ctx, hc.SubscribeParams{})
	sub := accept(t, srv)
	if ev := next(t, s); ev.Kind != hc.EventSnapshot || ev.Reconnect {
		t.Fatalf("first = %+v", ev)
	}
	_ = sub.Event(40, "t1", "title", map[string]any{"title": "a"})
	next(t, s)

	sub.Close() // core restart: the connection just ends
	if ev := next(t, s); ev.Kind != hc.EventDisconnected || ev.Err == nil {
		t.Fatalf("after close = %+v", ev)
	}
	sub = accept(t, srv)
	if ev := next(t, s); ev.Kind != hc.EventSnapshot || !ev.Reconnect || ev.Seq != 0 {
		t.Fatalf("resync = %+v", ev)
	}
	// seq restarted at 0 on the new core: low seqs are delivered again.
	_ = sub.Event(1, "t1", "title", map[string]any{"title": "b"})
	if ev := next(t, s); ev.Kind != hc.EventTitle || ev.Title != "b" {
		t.Fatalf("after resync = %+v", ev)
	}

	cancel()
	for range s.Events() {
		// drain until closed
	}
}

func TestSubscribeMissed(t *testing.T) {
	srv := hctest.NewServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := fastClient(srv.Path).Subscribe(ctx, hc.SubscribeParams{})
	sub := accept(t, srv)
	next(t, s)

	// missed carrying a snapshot: delivered as a snapshot, older events dropped.
	_ = sub.Notify("missed", map[string]any{"seq": 20, "terminals": []any{map[string]any{"address": "t5", "state": "live"}}})
	ev := next(t, s)
	if ev.Kind != hc.EventSnapshot || !ev.Missed || ev.Seq != 20 || len(ev.Terminals) != 1 {
		t.Fatalf("missed = %+v", ev)
	}
	_ = sub.Event(19, "t5", "title", map[string]any{"title": "stale"})
	_ = sub.Event(21, "t5", "title", map[string]any{"title": "fresh"})
	if ev := next(t, s); ev.Title != "fresh" {
		t.Fatalf("after missed = %+v", ev)
	}

	// missed without one: resubscribe at once for a fresh snapshot.
	_ = sub.Notify("missed", map[string]any{"seq": 30})
	if ev := next(t, s); ev.Kind != hc.EventDisconnected || !strings.Contains(ev.Err.Error(), "fell behind") {
		t.Fatalf("bare missed = %+v", ev)
	}
	accept(t, srv)
	if ev := next(t, s); ev.Kind != hc.EventSnapshot || !ev.Reconnect {
		t.Fatalf("resubscribe = %+v", ev)
	}
}

func TestSubscribeSilentConnectionTimesOut(t *testing.T) {
	srv := hctest.NewServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := fastClient(srv.Path)
	c.HeartbeatTimeout = 50 * time.Millisecond
	s := c.Subscribe(ctx, hc.SubscribeParams{})
	accept(t, srv)
	next(t, s)
	ev := next(t, s)
	if ev.Kind != hc.EventDisconnected || ev.Err == nil {
		t.Fatalf("silent = %+v", ev)
	}
	accept(t, srv)
	if ev := next(t, s); ev.Kind != hc.EventSnapshot || !ev.Reconnect {
		t.Fatalf("after silence = %+v", ev)
	}
}

func TestSubscribeErrorReplyRetries(t *testing.T) {
	srv := hctest.NewServer(t)
	srv.Fail("events.subscribe", hc.KindNotFound, "no terminal")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := fastClient(srv.Path).Subscribe(ctx, hc.SubscribeParams{Terminal: "t9"})
	ev := next(t, s)
	if ev.Kind != hc.EventDisconnected || !hc.IsKind(ev.Err, hc.KindNotFound) {
		t.Fatalf("err reply = %+v", ev)
	}
	if ev := next(t, s); ev.Kind != hc.EventDisconnected {
		t.Fatalf("retry = %+v", ev)
	}
	cancel()
	for ev := range s.Events() {
		if ev.Kind != hc.EventDisconnected || errors.Is(ev.Err, context.Canceled) {
			t.Fatalf("after cancel = %+v", ev) // a cancelled stream closes without a disconnect
		}
	}
}
