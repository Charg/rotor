package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Subscription types rotor uses. herdr has more; any of them can be passed as a Subscription.
const (
	SubAgentStatusChanged = "pane.agent_status_changed" // needs PaneID
	SubPaneExited         = "pane.exited"
	SubPaneClosed         = "pane.closed"
	SubTabClosed          = "tab.closed"
)

// Subscription is one entry of events.subscribe's subscription list.
type Subscription struct {
	Type   string `json:"type"`
	PaneID string `json:"pane_id,omitempty"`
}

// LifecycleSubscriptions are the server-wide events rotor watches: pane exits and closes, and tab
// closes.
func LifecycleSubscriptions() []Subscription {
	return []Subscription{{Type: SubPaneExited}, {Type: SubPaneClosed}, {Type: SubTabClosed}}
}

// AgentStatusSubscription watches one pane's agent status. herdr has no server-wide form of it.
func AgentStatusSubscription(paneID string) Subscription {
	return Subscription{Type: SubAgentStatusChanged, PaneID: paneID}
}

// EventKind names an event. Real events carry herdr's wire name; Connected and Disconnected are
// synthesised by the stream.
type EventKind string

// Event kinds.
const (
	// EventConnected: a subscription is (re)established. Events may have been missed before it, so
	// resync from Snapshot. Event.Reconnect is false only for the stream's first connection.
	EventConnected EventKind = "connected"
	// EventDisconnected: the subscription failed or dropped (Event.Err says why). The stream retries
	// with backoff; a *ProtocolError here won't clear until herdr is restarted on another version.
	EventDisconnected EventKind = "disconnected"

	EventAgentStatusChanged EventKind = "pane.agent_status_changed"
	EventPaneExited         EventKind = "pane_exited"
	EventPaneClosed         EventKind = "pane_closed"
	EventTabClosed          EventKind = "tab_closed"
)

// Event is one item on a Stream. Fields not carried by an event's kind are empty; Raw holds the
// event's data object for kinds this package doesn't decode.
type Event struct {
	Kind        EventKind
	WorkspaceID string
	TabID       string
	PaneID      string
	Agent       string
	AgentStatus AgentStatus
	Reconnect   bool
	Err         error
	Raw         json.RawMessage
}

// Stream is a live, self-reconnecting event subscription.
type Stream interface {
	// Events delivers events until the Subscribe context is done, then is closed.
	Events() <-chan Event
	// SetSubscriptions replaces the subscription list. herdr can't amend a subscription, so this
	// reconnects, and an EventConnected with Reconnect set follows.
	SetSubscriptions(subs []Subscription)
}

// Backoff bounds the delay between reconnect attempts; it doubles from Min up to Max.
type Backoff struct {
	Min, Max time.Duration
}

// DefaultBackoff is the reconnect backoff New uses.
var DefaultBackoff = Backoff{Min: 100 * time.Millisecond, Max: 5 * time.Second}

var errResubscribe = errors.New("subscriptions changed")

type stream struct {
	c       *Client
	ch      chan Event
	changed chan struct{}

	mu   sync.Mutex
	subs []Subscription
}

// Subscribe opens events.subscribe and keeps it open, reconnecting with backoff, until ctx is done.
// Pane-scoped subscriptions for panes that no longer exist are dropped at each (re)connect, since
// herdr rejects the whole request otherwise and pane IDs are never reused.
func (c *Client) Subscribe(ctx context.Context, subs []Subscription) Stream {
	s := &stream{c: c, ch: make(chan Event, 64), changed: make(chan struct{}, 1), subs: subs}
	go s.run(ctx)
	return s
}

func (s *stream) Events() <-chan Event { return s.ch }

func (s *stream) SetSubscriptions(subs []Subscription) {
	s.mu.Lock()
	s.subs = append([]Subscription(nil), subs...)
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *stream) run(ctx context.Context) {
	defer close(s.ch)
	b := s.c.Backoff
	if b.Min <= 0 {
		b = DefaultBackoff
	}
	delay := b.Min
	connected := false
	for ctx.Err() == nil {
		ok, err := s.session(ctx, connected)
		if ctx.Err() != nil {
			return
		}
		if ok {
			connected = true
			delay = b.Min
		}
		if errors.Is(err, errResubscribe) {
			continue
		}
		if !s.emit(ctx, Event{Kind: EventDisconnected, Err: err}) {
			return
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-s.changed:
			t.Stop()
		}
		delay = min(delay*2, b.Max)
	}
}

// session runs one connection. ok reports whether the subscription was established.
func (s *stream) session(ctx context.Context, reconnect bool) (ok bool, err error) {
	// Drain a pending change: this connection uses the current list.
	select {
	case <-s.changed:
	default:
	}
	if err := s.c.CheckProtocol(ctx); err != nil {
		return false, err
	}
	subs, err := s.liveSubs(ctx)
	if err != nil {
		return false, err
	}
	conn, dec, err := s.c.send(ctx, "events.subscribe", struct {
		Subscriptions []Subscription `json:"subscriptions"`
	}{subs})
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()

	connCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(connCtx, func() { _ = conn.Close() })
	defer stop()
	go func() {
		select {
		case <-s.changed:
			cancel(errResubscribe)
		case <-connCtx.Done():
		}
	}()
	fail := func(err error) error {
		if cause := context.Cause(connCtx); errors.Is(cause, errResubscribe) {
			return cause
		}
		return err
	}

	raw, err := s.c.readResponse(connCtx, dec, "events.subscribe")
	if err != nil {
		return false, fail(err)
	}
	if err := decodeResult("events.subscribe", raw, "subscription_started", nil); err != nil {
		return false, err
	}
	if !s.emit(ctx, Event{Kind: EventConnected, Reconnect: reconnect}) {
		return true, ctx.Err()
	}
	for {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := dec.Decode(&env); err != nil {
			return true, fail(fmt.Errorf("herdr event stream: %w", err))
		}
		ev, err := decodeEvent(env.Event, env.Data)
		if err != nil {
			return true, err
		}
		if !s.emit(ctx, ev) {
			return true, ctx.Err()
		}
	}
}

// liveSubs returns the current subscriptions minus pane-scoped ones for panes that are gone, and
// forgets those for good.
func (s *stream) liveSubs(ctx context.Context) ([]Subscription, error) {
	s.mu.Lock()
	subs := append([]Subscription(nil), s.subs...)
	s.mu.Unlock()
	needPanes := false
	for _, sub := range subs {
		needPanes = needPanes || sub.PaneID != ""
	}
	if !needPanes {
		return subs, nil
	}
	panes, err := s.c.ListPanes(ctx, "")
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(panes))
	for _, p := range panes {
		live[p.ID] = true
	}
	kept := subs[:0]
	for _, sub := range subs {
		if sub.PaneID == "" || live[sub.PaneID] {
			kept = append(kept, sub)
		}
	}
	s.mu.Lock()
	s.subs = append([]Subscription(nil), kept...)
	s.mu.Unlock()
	return kept, nil
}

func (s *stream) emit(ctx context.Context, ev Event) bool {
	select {
	case s.ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func decodeEvent(name string, data json.RawMessage) (Event, error) {
	var d struct {
		WorkspaceID string      `json:"workspace_id"`
		TabID       string      `json:"tab_id"`
		PaneID      string      `json:"pane_id"`
		Agent       string      `json:"agent"`
		AgentStatus AgentStatus `json:"agent_status"`
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &d); err != nil {
			return Event{}, fmt.Errorf("herdr event %s: %w", name, err)
		}
	}
	kind := EventKind(name)
	if kind == "pane_agent_status_changed" {
		kind = EventAgentStatusChanged
	}
	return Event{
		Kind: kind, WorkspaceID: d.WorkspaceID, TabID: d.TabID, PaneID: d.PaneID,
		Agent: d.Agent, AgentStatus: d.AgentStatus, Raw: data,
	}, nil
}
