package goal

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/ticket"
)

// Rule allows the listed actors to move a goal from one status to another.
type Rule struct {
	From, To Status
	Actors   []ticket.Actor
	// Guard says what Transition (or the action calling it) checks beyond the actor.
	Guard string
}

var (
	human    = []ticket.Actor{ticket.Human}
	director = []ticket.Actor{ticket.Director}
)

// Rules is a goal's state machine. Anything not listed is rejected.
var Rules = []Rule{
	{Draft, Active, human, "rotor goal start: a person only (action.PersonOnly); done_when is set"},
	// Stop triggers and a second failed tick hold it (rotor); a person or mgmt pauses it (mgmt
	// runs as a human actor); the director stops at a checkpoint.
	{Active, Held, []ticket.Actor{ticket.Rotor, ticket.Human, ticket.Director},
		"needs a hold reason: paused for a person, checkpoint for the director"},
	{Held, Active, human, "rotor goal resume: a person only; a budget hold only once budget.total is above spend"},
	{Active, Confirm, director, "rotor goal done with done = confirm; a measure, when set, meets done_when"},
	{Active, Done, director, "rotor goal done with done = director; a measure, when set, meets done_when"},
	{Confirm, Done, human, "rotor goal accept: a person only; a measure, when set, meets done_when"},
	{Confirm, Active, human, "rotor goal reopen --note: a person only; the note goes to steering.md"},
	{Draft, Abandoned, human, "rotor goal abandon: a person only"},
	{Active, Abandoned, human, "rotor goal abandon: its ready jobs are parked or, dispatched before, failed"},
	{Held, Abandoned, human, "rotor goal abandon"},
	{Confirm, Abandoned, human, "rotor goal abandon"},
}

// TransitionError is a move Rules rejects.
type TransitionError struct {
	From, To Status
	Actor    ticket.Actor
	// Allowed lists the actors that may make this move; empty when no rule covers it.
	Allowed []ticket.Actor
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

// Check reports whether actor may move a goal from one status to another, by Rules alone (the
// guards are Transition's).
func Check(from, to Status, actor ticket.Actor) error {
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
