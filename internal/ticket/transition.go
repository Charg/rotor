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
	Worker Actor = "worker" // a feature's worker, scoped to $ROTOR_JOB
	Rotor  Actor = "rotor"  // the reconciler and rotor's own commands (dispatch, grade, reap)
	// Director is a goal director's tick ($ROTOR_ROLE=director): it moves goals (internal/goal)
	// and readies, retries, parks, supersedes and tells the jobs it created (action.DirectorMay),
	// with their tickets.
	Director Actor = "director"
)

// Rule allows the listed actors to move from one status to another.
type Rule struct {
	From, To Status
	Actors   []Actor
}

// Rules is a ticket's state machine: every allowed transition. Anything not listed is rejected.
// A ticket is an item of its job's checklist; the job carries the lifecycle (see
// internal/job).
var Rules = []Rule{
	// A person readies a draft ticket, alone or with its job; a goal director, in a job it created.
	{Draft, Ready, []Actor{Human, Director}},
	// A person (or a director, in its own job) takes a ready ticket back to draft with its job
	// (rotor job park).
	{Ready, Draft, []Actor{Human, Director}},
	// The job's worker checks off one of its tickets (rotor ticket done).
	{Ready, Done, []Actor{Worker}},
	// The job's graders send a checked-off ticket back for revision.
	{Done, Ready, []Actor{Rotor}},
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
func Check(from, to Status, actor Actor) error { return CheckRules(Rules, from, to, actor) }

// CheckRules reports whether rules let actor move from one status to another.
func CheckRules(rules []Rule, from, to Status, actor Actor) error {
	for _, r := range rules {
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
	// From, if set, is the status the ticket must be in.
	From   Status
	To     Status
	Actor  Actor
	Detail string // free text for the event log, e.g. a failure reason
	// Goal and Tick name the goal director's tick that asks, logged on the event; empty, the
	// process's events.SetSource applies. cmd/rotor leaves them empty and relies on SetSource; set
	// them only for an in-process caller acting for a tick other than its process's Source (one
	// process serving several ticks), where a process-wide Source would be wrong.
	Goal string
	Tick int
	// Edit, if set, runs on the freshly read ticket after the transition is accepted and before it's
	// written, under the same lock, e.g. to append to the body. An error aborts the transition and
	// nothing is written.
	Edit func(*Ticket) error
	// Check, if set, replaces the package's Check for this move: the concern inbox has its own
	// rules for its tickets.
	Check func(from, to Status, actor Actor) error
}

// Transition moves a ticket under the main checkout root through the state machine. Under the
// ticket lock it re-reads the ticket from disk, checks the move against Rules, applies the status,
// runs req.Edit, writes the file atomically and appends one
// event to the log. It returns the ticket as written and the logged event.
func Transition(data string, req Request) (*Ticket, events.Event, error) {
	unlock, err := Lock(data)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	t, err := Find(data, req.ID)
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
		Actor: string(req.Actor), Detail: req.Detail, Goal: req.Goal, Tick: req.Tick,
	}
	if err := events.Append(data, ev); err != nil {
		return t, ev, fmt.Errorf("ticket %s written but event not logged: %w", req.ID, err)
	}
	return t, ev, nil
}
