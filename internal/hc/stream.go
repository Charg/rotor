package hc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"
)

// EventKind names a Stream event. Core events carry the core's type name; Snapshot,
// Disconnected and Heartbeat are the stream's own.
type EventKind string

// Event kinds.
const (
	// EventSnapshot: the full set of matching terminals (Event.Terminals). It starts every
	// connection and follows a missed. Replace your view with it: events may have been lost before.
	// Event.Reconnect is false only for the stream's first connection.
	EventSnapshot EventKind = "snapshot"
	// EventDisconnected: the subscription failed or dropped (Event.Err says why). The stream retries
	// with backoff and starts again with EventSnapshot.
	EventDisconnected EventKind = "disconnected"
	// EventHeartbeat: the core is alive; sent every 15s.
	EventHeartbeat EventKind = "heartbeat"

	EventCreated    EventKind = "created"  // Event.Created
	EventStatus     EventKind = "status"   // Event.Status, Event.Reported
	EventTurn       EventKind = "turn"     // Event.Turn, Event.TurnState
	EventTitle      EventKind = "title"    // Event.Title
	EventLabels     EventKind = "labels"   // Event.Labels: the whole new set
	EventFinished   EventKind = "finished" // Event.ExitCode, Signal, Reason
	EventRemoved    EventKind = "removed"
	EventLost       EventKind = "lost" // a kept terminal's program was lost; restarted follows
	EventRestarted  EventKind = "restarted"
	EventForeground EventKind = "foreground"
	EventKeep       EventKind = "keep"
	EventSize       EventKind = "size"
	EventDoc        EventKind = "doc"
)

// Event is one item on a Stream. Fields not carried by an event's kind are empty. Data holds the
// core's data object verbatim.
type Event struct {
	Kind EventKind
	Seq  uint64
	// Terminal is the address the event is about.
	Terminal string

	// Terminals is the snapshot (EventSnapshot).
	Terminals []Terminal
	// Reconnect marks a snapshot after the first connection.
	Reconnect bool
	// Missed marks a snapshot sent because this subscriber fell behind.
	Missed bool

	Created   *Terminal
	Status    *Status
	Reported  bool
	Turn      uint64
	TurnState string
	Title     string
	Labels    map[string]string

	ExitCode   *int
	Signal     *int
	Reason     string
	FinishedMS int64

	Err  error
	Data json.RawMessage
}

// Stream is a live, self-reconnecting events.subscribe.
type Stream interface {
	// Events delivers events until the Subscribe context is done, then is closed.
	Events() <-chan Event
}

// Backoff bounds the delay between reconnect attempts; it doubles from Min up to Max.
type Backoff struct {
	Min, Max time.Duration
}

// DefaultBackoff is the reconnect backoff New uses.
var DefaultBackoff = Backoff{Min: 200 * time.Millisecond, Max: 10 * time.Second}

// DefaultHeartbeatTimeout is three missed heartbeats.
const DefaultHeartbeatTimeout = 45 * time.Second

// errMissed: the core said we fell behind without sending a snapshot along; resubscribe at once.
var errMissed = errors.New("hc events: subscriber fell behind")

type stream struct {
	c      *Client
	params SubscribeParams
	ch     chan Event
}

// Subscribe opens events.subscribe and keeps it open, reconnecting with backoff, until ctx is
// done. Each connection begins with an EventSnapshot.
func (c *Client) Subscribe(ctx context.Context, p SubscribeParams) Stream {
	s := &stream{c: c, params: p, ch: make(chan Event, 64)}
	go s.run(ctx)
	return s
}

func (s *stream) Events() <-chan Event { return s.ch }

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
		if !s.emit(ctx, Event{Kind: EventDisconnected, Err: err}) {
			return
		}
		if errors.Is(err, errMissed) {
			continue
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		delay = min(delay*2, b.Max)
	}
}

type subscribeResult struct {
	Seq       uint64     `json:"seq"`
	Terminals []Terminal `json:"terminals"`
}

type eventParams struct {
	Seq      uint64          `json:"seq"`
	Terminal string          `json:"terminal"`
	Type     string          `json:"type"`
	Data     json.RawMessage `json:"data"`
}

// session runs one connection. ok reports whether the subscription was established.
func (s *stream) session(ctx context.Context, reconnect bool) (ok bool, err error) {
	conn, r, err := s.c.send(ctx, "events.subscribe", s.params)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	hb := s.c.HeartbeatTimeout
	if hb <= 0 {
		hb = DefaultHeartbeatTimeout
	}
	read := func() (message, error) {
		_ = conn.SetReadDeadline(time.Now().Add(hb))
		return readMessage(r)
	}

	_ = conn.SetReadDeadline(time.Now().Add(hb))
	raw, err := s.c.readResponse(ctx, r, "events.subscribe")
	if err != nil {
		return false, err
	}
	var snap subscribeResult
	if err := json.Unmarshal(raw, &snap); err != nil {
		return false, fmt.Errorf("hc events.subscribe: decode snapshot: %w", err)
	}
	if !s.emit(ctx, Event{Kind: EventSnapshot, Seq: snap.Seq, Terminals: snap.Terminals, Reconnect: reconnect}) {
		return true, ctx.Err()
	}
	base := snap.Seq
	for {
		m, err := read()
		if err != nil {
			return true, fmt.Errorf("hc event stream: %w", err)
		}
		var ev Event
		switch m.Method {
		case "event":
			var p eventParams
			if err := json.Unmarshal(m.Params, &p); err != nil {
				return true, fmt.Errorf("hc event: %w", err)
			}
			if p.Seq <= base {
				continue // already in the snapshot
			}
			if ev, err = decodeEvent(p); err != nil {
				return true, err
			}
		case "heartbeat":
			var p struct {
				Seq uint64 `json:"seq"`
			}
			_ = json.Unmarshal(m.Params, &p)
			ev = Event{Kind: EventHeartbeat, Seq: p.Seq}
		case "missed":
			var p struct {
				Seq       uint64      `json:"seq"`
				Terminals *[]Terminal `json:"terminals"`
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.Terminals == nil {
				return true, errMissed
			}
			base = p.Seq
			ev = Event{Kind: EventSnapshot, Seq: p.Seq, Terminals: *p.Terminals, Reconnect: true, Missed: true}
		default:
			continue
		}
		if !s.emit(ctx, ev) {
			return true, ctx.Err()
		}
	}
}

func (s *stream) emit(ctx context.Context, ev Event) bool {
	select {
	case s.ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func decodeEvent(p eventParams) (Event, error) {
	ev := Event{Kind: EventKind(p.Type), Seq: p.Seq, Terminal: p.Terminal, Data: p.Data}
	var err error
	switch ev.Kind {
	case EventCreated:
		var t Terminal
		err = json.Unmarshal(p.Data, &t)
		ev.Created = &t
	case EventStatus:
		var d struct {
			Status   *Status `json:"status"`
			Reported bool    `json:"reported"`
		}
		err = json.Unmarshal(p.Data, &d)
		ev.Status, ev.Reported = d.Status, d.Reported
	case EventTurn:
		var d struct {
			State string `json:"state"`
			Turn  uint64 `json:"turn"`
		}
		err = json.Unmarshal(p.Data, &d)
		ev.TurnState, ev.Turn = d.State, d.Turn
	case EventTitle:
		var d struct {
			Title string `json:"title"`
		}
		err = json.Unmarshal(p.Data, &d)
		ev.Title = d.Title
	case EventLabels:
		var d struct {
			Labels map[string]string `json:"labels"`
		}
		err = json.Unmarshal(p.Data, &d)
		ev.Labels = d.Labels
	case EventFinished:
		var d struct {
			ExitCode   *int   `json:"exit_code"`
			Signal     *int   `json:"signal"`
			Reason     string `json:"reason"`
			FinishedMS int64  `json:"finished_ms"`
		}
		err = json.Unmarshal(p.Data, &d)
		ev.ExitCode, ev.Signal, ev.Reason, ev.FinishedMS = d.ExitCode, d.Signal, d.Reason, d.FinishedMS
	}
	if err != nil {
		return Event{}, fmt.Errorf("hc event %s: %w", p.Type, err)
	}
	return ev, nil
}

// Mirror is a view of the core's terminals kept current from a Stream: feed it every event.
type Mirror struct {
	// Terminals by address.
	Terminals map[string]Terminal
	// Seq is the last event applied.
	Seq uint64
}

// Apply folds ev into the view and reports whether it changed anything.
func (m *Mirror) Apply(ev Event) bool {
	if m.Terminals == nil {
		m.Terminals = map[string]Terminal{}
	}
	if ev.Kind == EventSnapshot {
		m.Terminals = make(map[string]Terminal, len(ev.Terminals))
		for _, t := range ev.Terminals {
			m.Terminals[t.Address] = t
		}
		m.Seq = ev.Seq
		return true
	}
	if ev.Seq != 0 {
		m.Seq = max(m.Seq, ev.Seq)
	}
	if ev.Kind == EventCreated && ev.Created != nil {
		m.Terminals[ev.Created.Address] = *ev.Created
		return true
	}
	t, ok := m.Terminals[ev.Terminal]
	if !ok {
		return false
	}
	switch ev.Kind {
	case EventStatus:
		t.Status, t.Reported = ev.Status, ev.Reported || t.Reported
		t.StatusMS = time.Now().UnixMilli()
	case EventTurn:
		t.Turn = ev.Turn
	case EventTitle:
		t.Title = ev.Title
	case EventLabels:
		t.Labels = maps.Clone(ev.Labels)
	case EventFinished:
		t.State, t.Status = StateFinished, nil
		t.ExitCode, t.Signal, t.Reason, t.FinishedMS = ev.ExitCode, ev.Signal, ev.Reason, ev.FinishedMS
	case EventLost:
		t.Status = nil
	case EventRemoved:
		delete(m.Terminals, ev.Terminal)
		return true
	default:
		return false
	}
	m.Terminals[ev.Terminal] = t
	return true
}
