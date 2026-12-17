package limit

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// ResumeNote is the text an interrupted agent is sent once the hold has lifted.
func ResumeNote(s State) string {
	what := "API refusal"
	if s.Kind != "" {
		what = s.What()
	}
	return "rotor: the " + what + " that stopped your last turn has passed. Carry on where you stopped."
}

// Lifted reports whether s calls for its interrupted agents to be told to carry on at now: none
// is held back by it, and some are recorded.
func (s State) Lifted(now time.Time) bool {
	return !s.Holds(now) && (s.Up() || len(s.Interrupted) > 0)
}

// update reads the hold, applies fn and writes it when it changed.
func update(data string, fn func(*State) error) (State, error) {
	s, err := Read(data)
	if err != nil {
		return s, err
	}
	if err := fn(&s); err != nil {
		return s, err
	}
	return s, write(data, s)
}

func indexOf(list []Agent, terminal string) int {
	return slices.IndexFunc(list, func(a Agent) bool { return a.Terminal == terminal })
}

// MarkSending records that interrupted agent terminal's resume note is about to go out, before it
// is sent.
func MarkSending(data, terminal string, sending bool) error {
	_, err := update(data, func(s *State) error {
		if i := indexOf(s.Interrupted, terminal); i >= 0 {
			s.Interrupted[i].Sending = sending
		}
		return nil
	})
	return err
}

// Resumed moves interrupted agent terminal to State.Resumed, to watch its next idle turn after
// turn (the one its resume note went in at).
func Resumed(data, terminal string, turn uint64) error {
	_, err := update(data, func(s *State) error {
		i := indexOf(s.Interrupted, terminal)
		if i < 0 {
			return nil
		}
		a := s.Interrupted[i]
		s.Interrupted = slices.Delete(s.Interrupted, i, i+1)
		a.Sending, a.Turn, a.Watch = false, turn, ""
		if j := indexOf(s.Resumed, terminal); j >= 0 {
			s.Resumed[j] = a
		} else {
			s.Resumed = append(s.Resumed, a)
		}
		return nil
	})
	return err
}

// Gone forgets interrupted agent terminal, whose terminal is gone: there is no one to tell.
func Gone(data, terminal string) error {
	_, err := update(data, func(s *State) error {
		s.Interrupted = slices.DeleteFunc(s.Interrupted, func(a Agent) bool { return a.Terminal == terminal })
		return nil
	})
	return err
}

// Lower lowers a hold that lifted once every interrupted agent has been told to carry on or is
// gone, logging told and gone: LoweredPrefix when a hold was up, a plain note when rotor resume
// had already cleared it. Escalated and Resumed stay. It does nothing while agents remain to tell.
func Lower(data string, told, gone int, now time.Time) error {
	s, err := Read(data)
	if err != nil || len(s.Interrupted) > 0 || (!s.Up() && told+gone == 0) {
		return err
	}
	prev := s
	s.Kind, s.RateLimitType, s.Seen, s.Lifts = "", "", time.Time{}, time.Time{}
	if len(s.Escalated) == 0 && len(s.Resumed) == 0 {
		if err := os.Remove(Path(data)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if err := write(data, s); err != nil {
		return err
	}
	detail := fmt.Sprintf("told %d interrupted agent%s to carry on", told, plural(told))
	if gone > 0 {
		detail += fmt.Sprintf(", %d gone", gone)
	}
	if prev.Up() {
		return logEvent(data, now, LoweredPrefix+": "+prev.What()+" lifted; "+detail)
	}
	return logEvent(data, now, EventPrefix+detail)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// watch records what resumed agent a's idle turn ended on (ok, r), the first time Check reads it:
// a poisoned turn marks it WatchBricked, to be replaced, or gives up on a replacement that broke
// too (logged with toldSuffix, which escalate turns into a limited poisoned escalation); any other
// turn ends the watch. A refusal that raised the hold has already moved it to Interrupted.
func watch(data string, a Agent, r cost.Refused, ok bool, now time.Time) error {
	s, err := Read(data)
	if err != nil {
		return err
	}
	i := indexOf(s.Resumed, a.Terminal)
	if i < 0 || a.Turn <= s.Resumed[i].Turn || s.Resumed[i].Watch != "" {
		return nil
	}
	e := s.Resumed[i]
	var detail string
	switch {
	case ok && r.Kind == cost.RefusalPoisoned && e.Replaced:
		s.Resumed[i].Watch = WatchGaveUp
		detail = BrickedAgainDetail(e)
	case ok && r.Kind == cost.RefusalPoisoned:
		s.Resumed[i].Watch = WatchBricked
		detail = EventPrefix + e.String() + ": session " + e.Session + " can't carry on after the hold (" + r.Error + "); replacing it"
	default:
		s.Resumed = slices.Delete(s.Resumed, i, i+1)
	}
	if err := write(data, s); err != nil {
		return err
	}
	if detail == "" {
		return nil
	}
	return events.Append(data, events.Event{TS: now.UTC(), Ticket: e.Job, Actor: string(ticket.Rotor), Detail: detail})
}

// brickedAgainInfix is in the detail of a replacement that broke too (BrickedAgainDetail).
const brickedAgainInfix = ": its replacement can't carry on after the hold either; left as it is"

// BrickedAgainDetail is the event detail of giving up on agent a, a replacement whose session broke
// too. It ends in toldSuffix: mgmt hears of it (ParseBrickedAgain).
func BrickedAgainDetail(a Agent) string {
	return EventPrefix + a.String() + " (session " + a.Session + ")" + brickedAgainInfix + toldSuffix
}

// ParseBrickedAgain reports whether detail is a BrickedAgainDetail, and the agent it names.
func ParseBrickedAgain(detail string) (string, bool) {
	rest, ok := strings.CutPrefix(detail, EventPrefix)
	if !ok || !strings.HasSuffix(rest, brickedAgainInfix+toldSuffix) {
		return "", false
	}
	return strings.TrimSuffix(rest, brickedAgainInfix+toldSuffix), true
}

// Bricked returns the resumed agent at terminal when its session can't carry on and it waits to be
// replaced (WatchBricked).
func (s State) Bricked(terminal string) (Agent, bool) {
	if i := indexOf(s.Resumed, terminal); i >= 0 && s.Resumed[i].Watch == WatchBricked {
		return s.Resumed[i], true
	}
	return Agent{}, false
}

// GaveUp reports whether the resumed agent at terminal broke again and is left as it is.
func (s State) GaveUp(terminal string) bool {
	i := indexOf(s.Resumed, terminal)
	return i >= 0 && s.Resumed[i].Watch == WatchGaveUp
}

// Replaced records that bricked agent old was replaced by the agent at terminal with session,
// whose prompt went in at turn: it is watched in its place, and gives up if it breaks too.
func Replaced(data, old, terminal, session string, turn uint64) error {
	_, err := update(data, func(s *State) error {
		i := indexOf(s.Resumed, old)
		if i < 0 {
			return nil
		}
		a := &s.Resumed[i]
		a.Terminal, a.Session, a.Turn, a.Watch, a.Replaced = terminal, session, turn, "", true
		return nil
	})
	return err
}

// Interrupted is the hold's rule for a judging agent a (grader, reviewer or judge) that finished
// its turn with no usable output, before it is counted unusable. idle says the core still has its
// terminal live and idle at a.Turn; retries is how many times its round was retried. It waits
// (left as it is, not counted) when its turn ended on a hold refusal (Check, which raises the
// hold), when it is a replacement that broke after the hold too (State.GaveUp), or when the hold
// stops its retry starting. bricked says it was told to carry on after the hold and its session
// can't (State.Bricked), and no hold stops its replacement: replace it for the same round, uncounted.
func Interrupted(data string, a Agent, idle bool, retries int, b Backoff, now time.Time) (wait, bricked bool, err error) {
	if idle {
		r, ok, err := Check(data, a, b, now)
		if err != nil || (ok && IsHold(r.Kind)) {
			return true, false, err
		}
		if ok && r.Kind == cost.RefusalPoisoned {
			s, held, err := Held(data, now)
			if err != nil || s.GaveUp(a.Terminal) {
				return true, false, err
			}
			if _, ok := s.Bricked(a.Terminal); ok {
				return held, !held, nil
			}
		}
	}
	if retries == 0 {
		_, held, err := Held(data, now)
		return held, false, err
	}
	return false, false, nil
}
