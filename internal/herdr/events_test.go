package herdr_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/herdr"
	"github.com/Charg/rotor/internal/herdr/herdrtest"
)

func fastClient(path string) *herdr.Client {
	c := herdr.New(path)
	c.Backoff = herdr.Backoff{Min: time.Millisecond, Max: 5 * time.Millisecond}
	return c
}

func next(t *testing.T, events <-chan herdr.Event) herdr.Event {
	t.Helper()
	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("event stream closed")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return herdr.Event{}
}

func nextSub(t *testing.T, srv *herdrtest.Server) *herdrtest.SubConn {
	t.Helper()
	select {
	case sc := <-srv.Subscriptions():
		return sc
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a subscription")
	}
	return nil
}

// strip drops the raw payload so events compare by their decoded fields.
func strip(ev herdr.Event) herdr.Event {
	ev.Raw = nil
	return ev
}

func panes(ids ...string) map[string]any {
	ps := []any{}
	for _, id := range ids {
		ps = append(ps, map[string]any{"pane_id": id, "terminal_id": "t", "workspace_id": "w1", "tab_id": "w1:t1", "focused": false, "agent_status": "idle", "revision": 0})
	}
	return map[string]any{"type": "pane_list", "panes": ps}
}

func TestSubscribeStream(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Result("pane.list", panes("w1:p2"))
	subs := append(herdr.LifecycleSubscriptions(), herdr.AgentStatusSubscription("w1:p2"))
	events := fastClient(srv.Path).Subscribe(t.Context(), subs).Events()

	sc := nextSub(t, srv)
	if got := sc.Subscriptions(); !reflect.DeepEqual(got, subs) {
		t.Errorf("subscribed to %+v, want %+v", got, subs)
	}
	if ev := next(t, events); ev.Kind != herdr.EventConnected || ev.Reconnect {
		t.Fatalf("first event %+v, want initial connect", ev)
	}

	// Wire shapes as observed from herdr 0.9.5.
	send := []struct {
		event string
		data  map[string]any
	}{
		{"pane.agent_status_changed", map[string]any{"agent": "claude", "agent_status": "working", "pane_id": "w1:p2", "workspace_id": "w1"}},
		{"pane_exited", map[string]any{"pane_id": "w1:p2", "type": "pane_exited", "workspace_id": "w1"}},
		{"pane_closed", map[string]any{"pane_id": "w1:p2", "type": "pane_closed", "workspace_id": "w1"}},
		{"tab_closed", map[string]any{"tab_id": "w1:t2", "type": "tab_closed", "workspace_id": "w1"}},
		{"tab_created", map[string]any{"type": "tab_created", "tab": map[string]any{"tab_id": "w1:t3"}}},
	}
	want := []herdr.Event{
		{Kind: herdr.EventAgentStatusChanged, WorkspaceID: "w1", PaneID: "w1:p2", Agent: "claude", AgentStatus: herdr.StatusWorking},
		{Kind: herdr.EventPaneExited, WorkspaceID: "w1", PaneID: "w1:p2"},
		{Kind: herdr.EventPaneClosed, WorkspaceID: "w1", PaneID: "w1:p2"},
		{Kind: herdr.EventTabClosed, WorkspaceID: "w1", TabID: "w1:t2"},
		{Kind: "tab_created"},
	}
	for _, s := range send {
		if err := sc.Send(s.event, s.data); err != nil {
			t.Fatal(err)
		}
	}
	for i, w := range want {
		ev := next(t, events)
		if got := strip(ev); !reflect.DeepEqual(got, w) {
			t.Errorf("event %d\n got %+v\nwant %+v", i, got, w)
		}
		if len(ev.Raw) == 0 {
			t.Errorf("event %d has no raw data", i)
		}
	}
}

func TestSubscribeReconnects(t *testing.T) {
	srv := herdrtest.NewServer(t)
	events := fastClient(srv.Path).Subscribe(t.Context(), herdr.LifecycleSubscriptions()).Events()

	sc := nextSub(t, srv)
	next(t, events) // connected
	sc.Close()

	if ev := next(t, events); ev.Kind != herdr.EventDisconnected || ev.Err == nil {
		t.Fatalf("got %+v, want disconnected with an error", ev)
	}
	sc = nextSub(t, srv)
	if ev := next(t, events); ev.Kind != herdr.EventConnected || !ev.Reconnect {
		t.Fatalf("got %+v, want reconnect", ev)
	}
	if err := sc.Send("tab_closed", map[string]any{"tab_id": "w1:t2", "workspace_id": "w1"}); err != nil {
		t.Fatal(err)
	}
	if ev := next(t, events); ev.Kind != herdr.EventTabClosed || ev.TabID != "w1:t2" {
		t.Fatalf("got %+v after reconnect", ev)
	}
}

func TestSubscribeRetriesWhileServerDown(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Fail("ping", "internal", "starting up")
	events := fastClient(srv.Path).Subscribe(t.Context(), nil).Events()

	for range 3 {
		if ev := next(t, events); ev.Kind != herdr.EventDisconnected {
			t.Fatalf("got %+v, want disconnected", ev)
		}
	}
	srv.Result("ping", map[string]any{"type": "pong", "version": "0.9.5", "protocol": herdr.Protocol})
	for {
		ev := next(t, events)
		if ev.Kind == herdr.EventConnected {
			if ev.Reconnect {
				t.Error("first successful connection marked as a reconnect")
			}
			return
		}
	}
}

func TestSubscribeProtocolMismatch(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Result("ping", map[string]any{"type": "pong", "version": "0.10.0", "protocol": 23})
	events := fastClient(srv.Path).Subscribe(t.Context(), nil).Events()
	ev := next(t, events)
	var pe *herdr.ProtocolError
	if ev.Kind != herdr.EventDisconnected || !errors.As(ev.Err, &pe) || pe.Server != 23 {
		t.Fatalf("got %+v, want protocol mismatch", ev)
	}
}

func TestSubscribeDropsGonePanes(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Result("pane.list", panes("w1:p1"))
	subs := []herdr.Subscription{
		{Type: herdr.SubTabClosed},
		herdr.AgentStatusSubscription("w1:p1"),
		herdr.AgentStatusSubscription("w1:p9"),
	}
	fastClient(srv.Path).Subscribe(t.Context(), subs)
	got := nextSub(t, srv).Subscriptions()
	if want := subs[:2]; !reflect.DeepEqual(got, want) {
		t.Errorf("subscribed to %+v, want %+v", got, want)
	}
}

func TestSetSubscriptionsResubscribes(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Result("pane.list", panes("w1:p1", "w1:p2"))
	stream := fastClient(srv.Path).Subscribe(t.Context(), herdr.LifecycleSubscriptions())
	events := stream.Events()
	nextSub(t, srv)
	next(t, events)

	subs := append(herdr.LifecycleSubscriptions(), herdr.AgentStatusSubscription("w1:p2"))
	stream.SetSubscriptions(subs)
	if got := nextSub(t, srv).Subscriptions(); !reflect.DeepEqual(got, subs) {
		t.Errorf("resubscribed to %+v, want %+v", got, subs)
	}
	if ev := next(t, events); ev.Kind != herdr.EventConnected || !ev.Reconnect {
		t.Fatalf("got %+v, want reconnect", ev)
	}
}

func TestSubscribeClosesOnCancel(t *testing.T) {
	srv := herdrtest.NewServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	events := fastClient(srv.Path).Subscribe(ctx, nil).Events()
	nextSub(t, srv)
	next(t, events)
	cancel()
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("got an event after cancel, want the stream closed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream not closed after cancel")
	}
}

func TestSubscribeRejectedRequest(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Handle("events.subscribe", func(json.RawMessage) (any, error) {
		return nil, &herdr.Error{Code: herdr.CodePaneNotFound, Message: "pane w1:p9 not found"}
	})
	events := fastClient(srv.Path).Subscribe(t.Context(), nil).Events()
	if ev := next(t, events); ev.Kind != herdr.EventDisconnected || !herdr.IsCode(ev.Err, herdr.CodePaneNotFound) {
		t.Fatalf("got %+v", ev)
	}
}
