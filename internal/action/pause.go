package action

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/limit"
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

// Resume lets the reconciler start agents again (`rotor resume`, board key p on a paused or held
// board): it lowers the pause and the account hold (internal/limit), whichever are up, and says
// which. Clearing the hold also forgets which usage limits mgmt has heard of; the agents it
// interrupted are still told to carry on.
func Resume(data, by string, now time.Time) (string, error) {
	_, paused, err := pause.Read(data)
	if err != nil && !paused {
		return "", err
	}
	hold, err := limit.Read(data)
	if err != nil && !hold.Up() {
		return "", err
	}
	var lowered []string
	var errs []error
	if paused {
		if err := pause.Clear(data); err != nil {
			return "", err
		}
		lowered = append(lowered, "the pause")
		errs = append(errs, events.Append(data, events.Event{TS: now.UTC(), Actor: string(ticket.Human), Detail: "resumed by " + by}))
	}
	if _, err := limit.Clear(data); err != nil {
		return "", err
	}
	if hold.Up() {
		lowered = append(lowered, "the account hold ("+hold.What()+")")
		errs = append(errs, events.Append(data, events.Event{TS: now.UTC(), Actor: string(ticket.Human),
			Detail: limit.ClearedPrefix + " by " + by + ": " + hold.What()}))
	}
	if len(lowered) == 0 {
		return "not paused, and no account hold", errors.Join(errs...)
	}
	return "resumed: lowered " + strings.Join(lowered, " and ") + "; the reconciler starts agents again", errors.Join(errs...)
}

// Pauser names who is pausing or resuming: the user's login, else "human".
func Pauser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return string(ticket.Human)
}
