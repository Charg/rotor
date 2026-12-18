package director

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// TickPath is goal slug's current tick record, <data>/state/director/<slug>/tick.json.
func TickPath(data, slug string) string {
	return filepath.Join(data, goal.StateDir, slug, "tick.json")
}

// TickRecord is a goal's latest tick (TickPath): written before its agent starts, given its
// terminal once started, and its State once Collect read its result. With the event log's start
// notes it makes ticks idempotent across restarts: a record with a live terminal is a running tick,
// and nothing starts a second.
type TickRecord struct {
	N        int       `json:"n"`
	Triggers []Trigger `json:"triggers"`
	// Retry marks the one retry of a failed tick, Problem why that one failed.
	Retry   bool   `json:"retry,omitempty"`
	Problem string `json:"problem,omitempty"`
	// Since is when the tick's triggers were taken from (a retry keeps the failed tick's).
	Since   time.Time `json:"since"`
	Started time.Time `json:"started"`
	// Terminal, Tab, Session and Turn are its agent's, once started (Tab "" headless; Turn the one
	// its prompt went in at).
	Terminal string `json:"terminal,omitempty"`
	Tab      string `json:"tab,omitempty"`
	Session  string `json:"session,omitempty"`
	Turn     uint64 `json:"turn,omitempty"`
	// Notes are the ids of the steering notes the tick was given to acknowledge; NotesSeen the
	// highest note number a usable tick has acknowledged, carried from tick to tick.
	Notes     []string `json:"notes,omitempty"`
	NotesSeen int      `json:"notes_seen,omitempty"`
	// State is set once Collect read the result: done, failed or refused; "" while it runs.
	State TickState `json:"state,omitempty"`
	Ended time.Time `json:"ended,omitzero"`
}

// ReadTick reads goal slug's tick record; ok is false when the goal has had no tick.
func ReadTick(data, slug string) (r TickRecord, ok bool, err error) {
	b, err := os.ReadFile(TickPath(data, slug))
	if errors.Is(err, fs.ErrNotExist) {
		return TickRecord{}, false, nil
	}
	if err != nil {
		return TickRecord{}, false, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return TickRecord{}, false, fmt.Errorf("%s: %w", TickPath(data, slug), err)
	}
	return r, true, nil
}

// writeJSON writes v to path as indented JSON, only when that changes the file: any write under
// state/ wakes the reconciler.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return ticket.WriteAtomic(path, b)
}

// Last is the record as PlanGoal's LastTick, joined with its terminal: term, when found says the
// core has it. A collected record is its State. Otherwise the tick runs while its agent is busy,
// idle since before its prompt (a stale idle) or, with no terminal recorded yet, starting for less
// than StartingFor; any other way (idle after its turn, exited, gone) it ended, to be collected.
func (r TickRecord) Last(term hc.Terminal, found bool, now time.Time) LastTick {
	l := LastTick{N: r.N, Retry: r.Retry, Started: r.Started, Ended: r.Ended, Triggers: r.Triggers, Since: r.Since, State: r.State}
	if l.Since.IsZero() {
		l.Since = r.Started
	}
	if r.State != "" {
		return l
	}
	l.State = TickEnded
	switch {
	case r.Terminal == "":
		if now.Sub(r.Started) < StartingFor {
			l.State = TickRunning
		}
	case !found || !term.Live():
	case busy(term), term.LiveState().Phase == hc.PhaseIdle && term.Turn <= r.Turn:
		l.State = TickRunning
	}
	return l
}

// busy reports whether an agent terminal is still at its turn: booting, working or blocked on a
// person.
func busy(term hc.Terminal) bool {
	if !term.Live() {
		return false
	}
	switch term.LiveState().Phase {
	case hc.PhaseBooting, hc.PhaseWorking, hc.PhaseBlocked:
		return true
	}
	return false
}

// StartNote is a tick's start note, logged on its goal's event key (goal.EventKey): "director
// tick <n> <addr>, session <id>". cost.GoalRefs counts its session to the goal's spend, and
// TickStarts reads the numbers back.
func StartNote(n int, addr, session string) string {
	s := fmt.Sprintf("director tick %d %s", n, addr)
	if session != "" {
		s += ", session " + session
	}
	return s
}

var startRe = regexp.MustCompile(`^director tick (\d+) `)

// TickStarts is the highest tick number the event log's start notes give goal slug, 0 when it
// has had none: the next tick is one more.
func TickStarts(evs []events.Event, slug string) int {
	key := goal.EventKey(slug)
	n := 0
	for _, e := range evs {
		if e.Ticket != key {
			continue
		}
		if m := startRe.FindStringSubmatch(e.Detail); m != nil {
			if k, _ := strconv.Atoi(m[1]); k > n {
				n = k
			}
		}
	}
	return n
}
