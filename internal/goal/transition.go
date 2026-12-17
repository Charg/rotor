package goal

import (
	"errors"
	"fmt"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// Request asks Transition to move one goal.
type Request struct {
	Slug string
	// From, if set, is the status the goal must be in.
	From  Status
	To    Status
	Actor ticket.Actor
	// Hold is the reason of a move to held; it must be empty for any other move.
	Hold   Hold
	Detail string // free text for the event log
	// Edit, if set, runs on the freshly read goal after the move is accepted and before it's
	// written, under the same lock. An error aborts the transition and nothing is written.
	Edit func(*Goal) error
}

// Transition moves goal req.Slug through its state machine. Under the ticket lock it re-reads the
// goal from disk, checks the move against Rules and its guards (see the package doc), sets the
// status and the hold (cleared on leaving held), runs req.Edit, writes goal.md atomically and
// appends one event keyed EventKey(slug) to the log. It returns the goal as written and the
// logged event.
func Transition(data string, req Request) (*Goal, events.Event, error) {
	unlock, err := ticket.Lock(data)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	g, err := Load(data, req.Slug)
	if err != nil {
		return nil, events.Event{}, err
	}
	from := g.Status
	if req.From != "" && from != req.From {
		return nil, events.Event{}, fmt.Errorf("goal %s is %s, not %s", g.Slug, from, req.From)
	}
	if err := Check(from, req.To, req.Actor); err != nil {
		return nil, events.Event{}, fmt.Errorf("goal %s: %w", g.Slug, err)
	}
	if err := guard(data, g, req); err != nil {
		return nil, events.Event{}, fmt.Errorf("goal %s: %w", g.Slug, err)
	}
	g.setStatus(req.To)
	g.setHold(req.Hold)
	if req.Edit != nil {
		if err := req.Edit(g); err != nil {
			return nil, events.Event{}, fmt.Errorf("goal %s: %w", g.Slug, err)
		}
	}
	detail := req.Detail
	if req.Hold != "" {
		detail = join("hold: "+string(req.Hold), detail)
	}
	return write(data, g, from, req.To, req.Actor, detail)
}

// guard checks a move Rules allow against what the goal must be for it (the package doc lists
// them).
func guard(data string, g *Goal, req Request) error {
	if req.To == Held {
		switch {
		case !req.Hold.Valid():
			return fmt.Errorf("holding needs a reason: one of %v", Holds)
		case req.Actor == ticket.Human && req.Hold != HoldPaused:
			return fmt.Errorf("a person holds a goal only as %s, not %s", HoldPaused, req.Hold)
		case req.Actor == ticket.Director && req.Hold != HoldCheckpoint:
			return fmt.Errorf("the director holds a goal only at a %s, not %s", HoldCheckpoint, req.Hold)
		}
	} else if req.Hold != "" {
		return fmt.Errorf("a hold reason (%s) is only for a move to %s", req.Hold, Held)
	}
	switch {
	case g.Status == Draft && req.To == Active:
		if g.DoneWhen == "" {
			return errors.New("done_when is empty: say in goal.md when the goal is done before starting it")
		}
	case g.Status == Active && req.To == Confirm:
		if g.DoneMode() != DoneConfirm {
			return fmt.Errorf("it has done = %s: the director closes it (%s), not %s", g.DoneMode(), Done, Confirm)
		}
		return measureMet(data, g)
	case g.Status == Active && req.To == Done:
		if g.DoneMode() != DoneDirector {
			return fmt.Errorf("it has done = %s: propose done (%s) for a person to accept", g.DoneMode(), Confirm)
		}
		return measureMet(data, g)
	case g.Status == Confirm && req.To == Done:
		return measureMet(data, g)
	}
	return nil
}

// measureMet refuses a goal with a measure whose last usable point doesn't meet done_when. A goal
// with no measure passes: the director's or the person's judgement stands.
func measureMet(data string, g *Goal) error {
	if g.Measure == nil {
		return nil
	}
	p, ok, err := LastMeasure(data, g.Slug)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("it has a measure and no measure point yet: it can't be done until one meets done_when")
	}
	met, err := Met(g.DoneWhen, p)
	if err != nil {
		return fmt.Errorf("done_when: %w", err)
	}
	if !met {
		return fmt.Errorf("the last measure (%s) doesn't meet done_when (%s)", p, g.DoneWhen)
	}
	return nil
}

// Update edits goal slug without moving it: under the ticket lock it re-reads the goal, refuses a
// final one, runs edit, writes goal.md and appends one event (from and to both its status).
func Update(data, slug string, actor ticket.Actor, detail string, edit func(*Goal) error) (*Goal, events.Event, error) {
	unlock, err := ticket.Lock(data)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	g, err := Load(data, slug)
	if err != nil {
		return nil, events.Event{}, err
	}
	if g.Status.Final() {
		return nil, events.Event{}, fmt.Errorf("goal %s is %s: it no longer changes", slug, g.Status)
	}
	if edit != nil {
		if err := edit(g); err != nil {
			return nil, events.Event{}, fmt.Errorf("goal %s: %w", slug, err)
		}
	}
	return write(data, g, g.Status, g.Status, actor, detail)
}

func write(data string, g *Goal, from, to Status, actor ticket.Actor, detail string) (*Goal, events.Event, error) {
	if err := WriteFile(g); err != nil {
		return nil, events.Event{}, err
	}
	ev := events.Event{
		TS: time.Now().UTC(), Ticket: EventKey(g.Slug), From: string(from), To: string(to),
		Actor: string(actor), Detail: detail,
	}
	if err := events.Append(data, ev); err != nil {
		return g, ev, fmt.Errorf("goal %s written but event not logged: %w", g.Slug, err)
	}
	return g, ev, nil
}

func join(a, b string) string {
	if b == "" {
		return a
	}
	return a + "; " + b
}
