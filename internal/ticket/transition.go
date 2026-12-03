package ticket

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
)

// Actor is who asks for a transition.
type Actor string

// Actors.
const (
	Human  Actor = "human"  // a person, at the CLI or in the board
	Worker Actor = "worker" // the agent working the ticket, scoped to $ROTOR_TICKET
	Rotor  Actor = "rotor"  // the reconciler and rotor's own commands (dispatch, grade, reap)
)

// Rule allows the listed actors to move a ticket from one status to another.
type Rule struct {
	From, To Status
	Actors   []Actor
}

// Rules is the state machine: every allowed transition. Anything not listed is rejected.
var Rules = []Rule{
	{Draft, Ready, []Actor{Human}},
	{Ready, InProgress, []Actor{Rotor}},
	{InProgress, NeedsInput, []Actor{Worker}},
	{NeedsInput, InProgress, []Actor{Human}},
	{InProgress, Grading, []Actor{Worker}},
	{Grading, InProgress, []Actor{Rotor}},
	{Grading, Review, []Actor{Rotor}},
	{Review, Done, []Actor{Rotor}},
	{Review, InProgress, []Actor{Rotor}}, // the PR's required checks failed twice
	// A feature's worker checks off one of its tickets (rotor ticket done).
	{Ready, Done, []Actor{Worker}},
	// A feature's graders send a checked-off ticket back for revision.
	{Done, Ready, []Actor{Rotor}},
	// Any queued or active ticket can be failed; failed tickets go back to ready.
	{Ready, Failed, []Actor{Human, Rotor}},
	{InProgress, Failed, []Actor{Human, Rotor}},
	{NeedsInput, Failed, []Actor{Human, Rotor}},
	{Grading, Failed, []Actor{Human, Rotor}},
	{Review, Failed, []Actor{Human, Rotor}},
	{Failed, Ready, []Actor{Human, Rotor}},
}

// TransitionError is a transition the state machine rejects.
type TransitionError struct {
	From, To Status
	Actor    Actor
	// Allowed lists the actors that may make this move; empty when no rule covers it.
	Allowed []Actor
}

func (e *TransitionError) Error() string {
	if len(e.Allowed) == 0 {
		return fmt.Sprintf("cannot move from %s to %s", e.From, e.To)
	}
	names := make([]string, len(e.Allowed))
	for i, a := range e.Allowed {
		names[i] = string(a)
	}
	return fmt.Sprintf("%s → %s is for %s, not %s", e.From, e.To, strings.Join(names, " or "), e.Actor)
}

// Check reports whether actor may move a ticket from one status to another.
func Check(from, to Status, actor Actor) error {
	for _, r := range Rules {
		if r.From == from && r.To == to {
			if slices.Contains(r.Actors, actor) {
				return nil
			}
			return &TransitionError{From: from, To: to, Actor: actor, Allowed: r.Actors}
		}
	}
	return &TransitionError{From: from, To: to, Actor: actor}
}

// Request asks Transition to move one ticket.
type Request struct {
	ID ID
	// From, if set, is the status the ticket must be in. Commands that share a target (ready and
	// retry both go to ready) use it to refuse the other's source state.
	From   Status
	To     Status
	Actor  Actor
	Detail string // free text for the event log, e.g. a failure reason
	// Edit, if set, runs on the freshly read ticket after the transition is accepted and before it's
	// written, under the same lock: set fields (worker, branch, attempts) or append to the body. An
	// error aborts the transition and nothing is written.
	Edit func(*Ticket) error
	// Check, if set, replaces the package's Check for this move: the concern inbox has its own
	// rules for its tickets.
	Check func(from, to Status, actor Actor) error
}

// Transition moves a ticket under the main checkout root through the state machine. Under the
// ticket lock it re-reads the ticket from disk, checks the move against Rules, applies the status
// (and failed → ready resets attempts), runs req.Edit, writes the file atomically and appends one
// event to the log. It returns the ticket as written and the logged event.
func Transition(root string, req Request) (*Ticket, events.Event, error) {
	unlock, err := Lock(root)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	t, err := Find(root, req.ID)
	if err != nil {
		return nil, events.Event{}, err
	}
	from := t.Status
	if req.From != "" && from != req.From {
		return nil, events.Event{}, fmt.Errorf("ticket %s is %s, not %s", req.ID, from, req.From)
	}
	check := Check
	if req.Check != nil {
		check = req.Check
	}
	if err := check(from, req.To, req.Actor); err != nil {
		return nil, events.Event{}, fmt.Errorf("ticket %s: %w", req.ID, err)
	}
	t.SetStatus(req.To)
	if from == Failed && req.To == Ready {
		t.SetAttempts(0)
	}
	if req.Edit != nil {
		if err := req.Edit(t); err != nil {
			return nil, events.Event{}, fmt.Errorf("ticket %s: %w", req.ID, err)
		}
	}
	if err := WriteFile(t); err != nil {
		return nil, events.Event{}, err
	}
	ev := events.Event{
		TS: time.Now().UTC(), Ticket: req.ID.String(), From: string(from), To: string(req.To),
		Actor: string(req.Actor), Detail: req.Detail,
	}
	if err := events.Append(root, ev); err != nil {
		return t, ev, fmt.Errorf("ticket %s written but event not logged: %w", req.ID, err)
	}
	return t, ev, nil
}

// Update edits a ticket under root without moving it: under the ticket lock it re-reads the
// ticket, checks it is still in status from, runs edit, writes the file and appends one event
// (From and To both from) to the log. Rotor uses it to record facts that come with no status
// change, such as a worker restarted on the same branch.
func Update(root string, id ID, from Status, actor Actor, detail string, edit func(*Ticket) error) (*Ticket, events.Event, error) {
	unlock, err := Lock(root)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	t, err := Find(root, id)
	if err != nil {
		return nil, events.Event{}, err
	}
	if t.Status != from {
		return nil, events.Event{}, fmt.Errorf("ticket %s is %s, not %s", id, t.Status, from)
	}
	if edit != nil {
		if err := edit(t); err != nil {
			return nil, events.Event{}, fmt.Errorf("ticket %s: %w", id, err)
		}
	}
	if err := WriteFile(t); err != nil {
		return nil, events.Event{}, err
	}
	ev := events.Event{
		TS: time.Now().UTC(), Ticket: id.String(), From: string(from), To: string(from),
		Actor: string(actor), Detail: detail,
	}
	if err := events.Append(root, ev); err != nil {
		return t, ev, fmt.Errorf("ticket %s written but event not logged: %w", id, err)
	}
	return t, ev, nil
}
