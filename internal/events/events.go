// Package events reads and appends rotor's event log, <data>/state/events.jsonl: one JSON object
// per line, oldest first.
//
// An event a goal director's tick causes names the goal and the tick (Goal, Tick; omitted
// otherwise). cmd/rotor sets the process's Source before every command, which Append stamps on
// any event that names no goal, so every line a tick's command writes carries them: that is the
// one mechanism commands use. A request's own Goal and Tick (job.Request, ticket.Request,
// job.NewRequest) win over the Source; they are for an in-process caller acting for a tick that
// isn't its process's Source, and job.New's created_by stamp. Readers match a tick's events by (Goal, Tick), never
// by reading its transcript.
package events

import (
	"github.com/Charg/rotor/internal/home"

	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// File is the event log's path relative to the main checkout.
const File = home.State + "/events.jsonl"

// Event is one line of the log. Ticket, From and To are a ticket ID and statuses for a transition;
// events that aren't transitions (hooks, escalations) may leave From and To empty.
type Event struct {
	TS     time.Time `json:"ts"`
	Ticket string    `json:"ticket"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Actor  string    `json:"actor"`
	Detail string    `json:"detail"`
	// Goal and Tick name the goal director's tick that caused the event; both are empty for
	// anything else, and in lines written before they existed.
	Goal string `json:"goal,omitempty"`
	Tick int    `json:"tick,omitempty"`
}

// Source is the goal director's tick a process acts for: SetSource stamps it on what Append
// writes.
type Source struct {
	Goal string
	Tick int
}

var source atomic.Pointer[Source]

// SetSource makes Append stamp s's Goal and Tick on every event that names no goal, until it is
// set again; the zero Source stops it. cmd/rotor sets it before every command, from
// $ROTOR_GOAL and $ROTOR_TICK when the caller is a director's tick, so every event the tick causes
// (transitions, concerns, log lines) carries them without each caller passing them on.
func SetSource(s Source) {
	if s == (Source{}) {
		source.Store(nil)
		return
	}
	source.Store(&s)
}

// Path returns the event log's path under the main checkout root.
func Path(data string) string { return filepath.Join(data, File) }

// Append writes e as one line to root's event log, creating it if needed. A zero TS is set to now,
// and an event with no Goal gets the process's Source (SetSource), if any.
// The line goes out in a single O_APPEND write, so concurrent appenders don't interleave.
func Append(data string, e Event) error {
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	if s := source.Load(); s != nil && e.Goal == "" {
		e.Goal, e.Tick = s.Goal, s.Tick
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	path := Path(data)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Read returns every event in root's log, oldest first. A missing log is empty.
func Read(data string) ([]Event, error) {
	f, err := os.Open(Path(data))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for n := 1; sc.Scan(); n++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", File, n, err)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}
