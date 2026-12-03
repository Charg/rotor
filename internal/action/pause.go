package action

import (
	"os"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/ticket"
)

// Pause stops the reconciler starting agents (`rotor pause`, board key p): no dispatch, no
// redispatch, no grader. Running work goes on: reaps, review watching, answers and escalations.
// by names who paused, for the board and the log. Pausing again keeps the first pause.
func Pause(root, by string, now time.Time) (string, error) {
	if s, ok, err := pause.Read(root); err != nil {
		return "", err
	} else if ok {
		return "already " + s.String(), nil
	}
	s := pause.State{By: by, At: now.UTC()}
	if err := pause.Set(root, s); err != nil {
		return "", err
	}
	return s.String() + ": no new agents start; running work goes on",
		events.Append(root, events.Event{TS: now.UTC(), Actor: string(ticket.Human), Detail: "paused by " + by})
}

// Resume lets the reconciler start agents again (`rotor resume`, board key p on a paused board).
func Resume(root, by string, now time.Time) (string, error) {
	if _, ok, err := pause.Read(root); err != nil && !ok {
		return "", err
	} else if !ok {
		return "not paused", nil
	}
	if err := pause.Clear(root); err != nil {
		return "", err
	}
	return "resumed: the reconciler starts agents again",
		events.Append(root, events.Event{TS: now.UTC(), Actor: string(ticket.Human), Detail: "resumed by " + by})
}

// Pauser names who is pausing or resuming: the user's login, else "human".
func Pauser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return string(ticket.Human)
}
