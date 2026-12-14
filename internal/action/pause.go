package action

import (
	"os"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/ticket"
)

// Pause stops the reconciler starting agents (`rotor pause`, board key p): no dispatch, no
// redispatch, no grader. Running work goes on: reaps, merge watching, answers and escalations.
// by names who paused, for the board and the log. Pausing again keeps the first pause.
func Pause(data, by string, now time.Time) (string, error) {
	if s, ok, err := pause.Read(data); err != nil {
		return "", err
	} else if ok {
		return "already " + s.String(), nil
	}
	s := pause.State{By: by, At: now.UTC()}
	if err := pause.Set(data, s); err != nil {
		return "", err
	}
	return s.String() + ": no new agents start; running work goes on",
		events.Append(data, events.Event{TS: now.UTC(), Actor: string(ticket.Human), Detail: "paused by " + by})
}

// Resume lets the reconciler start agents again (`rotor resume`, board key p on a paused board).
func Resume(data, by string, now time.Time) (string, error) {
	if _, ok, err := pause.Read(data); err != nil && !ok {
		return "", err
	} else if !ok {
		return "not paused", nil
	}
	if err := pause.Clear(data); err != nil {
		return "", err
	}
	return "resumed: the reconciler starts agents again",
		events.Append(data, events.Event{TS: now.UTC(), Actor: string(ticket.Human), Detail: "resumed by " + by})
}

// Pauser names who is pausing or resuming: the user's login, else "human".
func Pauser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return string(ticket.Human)
}
