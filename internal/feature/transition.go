package feature

import (
	"fmt"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// Request asks Transition to move one feature.
type Request struct {
	Serial int
	// From, if set, is the status the feature must be in.
	From   ticket.Status
	To     ticket.Status
	Actor  ticket.Actor
	Detail string // free text for the event log
	// Edit, if set, runs on the freshly read feature after the transition is accepted and before
	// it's written, under the same lock. An error aborts the transition and nothing is written.
	Edit func(*Feature) error
}

// Transition moves a feature under the main checkout root through the state machine (ticket.Rules).
// Under the ticket lock it re-reads the feature from disk, checks the move, applies the status (and
// failed → ready resets attempts), runs req.Edit, writes the spec atomically and appends one event
// to the log, with the feature's serial as the event's ticket. It returns the feature as written and
// the logged event.
func Transition(root string, req Request) (*Feature, events.Event, error) {
	unlock, err := ticket.Lock(root)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	id := FormatSerial(req.Serial)
	f, err := Find(root, req.Serial)
	if err != nil {
		return nil, events.Event{}, err
	}
	from := f.Status
	if req.From != "" && from != req.From {
		return nil, events.Event{}, fmt.Errorf("feature %s is %s, not %s", id, from, req.From)
	}
	if err := Check(from, req.To, req.Actor); err != nil {
		return nil, events.Event{}, fmt.Errorf("feature %s: %w", id, err)
	}
	f.SetStatus(req.To)
	if from == ticket.Failed && req.To == ticket.Ready {
		f.SetAttempts(0)
	}
	if req.Edit != nil {
		if err := req.Edit(f); err != nil {
			return nil, events.Event{}, fmt.Errorf("feature %s: %w", id, err)
		}
	}
	return write(root, f, from, req.To, req.Actor, req.Detail)
}

// Check reports whether actor may move a feature from one status to another: ticket.Rules, less
// ready → done and done → ready, which only check off a feature's ticket and reopen it.
func Check(from, to ticket.Status, actor ticket.Actor) error {
	if (from == ticket.Ready && to == ticket.Done) || (from == ticket.Done && to == ticket.Ready) {
		return &ticket.TransitionError{From: from, To: to, Actor: actor}
	}
	return ticket.Check(from, to, actor)
}

// Update edits a feature under root without moving it: under the ticket lock it re-reads the
// feature, checks it is still in status from, runs edit, writes the spec and appends one event
// (From and To both from) to the log.
func Update(root string, serial int, from ticket.Status, actor ticket.Actor, detail string, edit func(*Feature) error) (*Feature, events.Event, error) {
	unlock, err := ticket.Lock(root)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	id := FormatSerial(serial)
	f, err := Find(root, serial)
	if err != nil {
		return nil, events.Event{}, err
	}
	if f.Status != from {
		return nil, events.Event{}, fmt.Errorf("feature %s is %s, not %s", id, f.Status, from)
	}
	if edit != nil {
		if err := edit(f); err != nil {
			return nil, events.Event{}, fmt.Errorf("feature %s: %w", id, err)
		}
	}
	return write(root, f, from, from, actor, detail)
}

func write(root string, f *Feature, from, to ticket.Status, actor ticket.Actor, detail string) (*Feature, events.Event, error) {
	if err := WriteFile(f); err != nil {
		return nil, events.Event{}, err
	}
	ev := events.Event{
		TS: time.Now().UTC(), Ticket: f.ID(), From: string(from), To: string(to),
		Actor: string(actor), Detail: detail,
	}
	if err := events.Append(root, ev); err != nil {
		return f, ev, fmt.Errorf("feature %s written but event not logged: %w", f.ID(), err)
	}
	return f, ev, nil
}
