package director

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/concern"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
)

// Result is what a tick writes to $ROTOR_RESULT (ResultPath). Rotor reads it only through
// ParseResult and copies it into the tick's log record (TickLog) with the cross-check.
type Result struct {
	// Summary says what the tick saw and did, for the board's timeline; required.
	Summary string `json:"summary"`
	// Phase is the current-phase line (also kept in notes.md); the board shows it on the card.
	Phase string `json:"phase"`
	// Notes acknowledge every steering note given to the tick, by id, each with what it did about it.
	Notes []NoteAck `json:"notes"`
	// Actions are the rotor commands the tick ran, each with a reason.
	Actions []Did `json:"actions"`
	// Idle says the tick chose to do nothing, and why (a usable result with no actions).
	Idle string `json:"idle,omitempty"`
	// Checkpoint names the goal.md checkpoint the tick reached: rotor holds the goal there
	// (goal.HoldCheckpoint) for a person.
	Checkpoint string `json:"checkpoint,omitempty"`
}

// NoteAck acknowledges one steering note.
type NoteAck struct {
	ID       string `json:"id"`
	Response string `json:"response"`
}

// Did is one command the tick ran: its rotor subcommand ("job new", "job ready", "goal done"),
// the job it acted on ("" for goal-level ones) and why.
type Did struct {
	Command string `json:"command"`
	Job     string `json:"job,omitempty"`
	Reason  string `json:"reason"`
}

// Logged is a command the event log records for the tick (LoggedOf).
type Logged struct {
	Command string `json:"command"`
	Job     string `json:"job,omitempty"`
}

// Check is the cross-check of a result against the event log.
type Check struct {
	// Unreported are logged commands the result doesn't list: kept on the record and shown on
	// the board, but the tick stays usable (its work is done; a retry wouldn't undo it).
	Unreported []Logged
}

var serialRe = regexp.MustCompile(`^\d{5}$`)

// LoggedOf are the commands the event log records for goal slug's tick n: the events stamped with
// that goal and tick (events.SetSource), read back as commands. A job's "created (<kind>)" is
// job new, draft → ready job ready, failed → ready job retry, → superseded job supersede; a
// raised concern is concern; the goal moving to confirm or done is goal done. Anything else (a
// relate, an edit) logs nothing ParseResult can check.
func LoggedOf(evs []events.Event, slug string, n int) []Logged {
	var out []Logged
	add := func(l Logged) {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	key := goal.EventKey(slug)
	for _, e := range evs {
		if e.Goal != slug || e.Tick != n {
			continue
		}
		switch {
		case strings.HasPrefix(e.Detail, concern.RaisedDetail):
			add(Logged{Command: "concern"})
		case e.Ticket == key && (e.To == string(goal.Confirm) || e.To == string(goal.Done)):
			add(Logged{Command: "goal done"})
		case !serialRe.MatchString(e.Ticket):
		case strings.HasPrefix(e.Detail, job.CreatedDetail+" ("):
			add(Logged{Command: "job new", Job: e.Ticket})
		case e.To == "ready" && e.From == "draft":
			add(Logged{Command: "job ready", Job: e.Ticket})
		case e.To == "ready" && e.From == "failed":
			add(Logged{Command: "job retry", Job: e.Ticket})
		case e.To == "superseded":
			add(Logged{Command: "job supersede", Job: e.Ticket})
		}
	}
	return out
}

// ParseResult parses a tick's result and judges it. problem is why it is unusable ("" when it is
// usable): no or invalid JSON, no summary, an unacknowledged steering note, an action without a
// reason, no actions and no idle reason, or an action listed that the event log doesn't have
// (claimed but not done; only commands LoggedOf can see are checked). An unusable result gets one
// retry tick with the same triggers.
func ParseResult(data []byte, notes []string, logged []Logged) (Result, Check, string) {
	var r Result
	var c Check
	if len(strings.TrimSpace(string(data))) == 0 {
		return r, c, "no result written"
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, c, "result is not JSON: " + err.Error()
	}
	if strings.TrimSpace(r.Summary) == "" {
		return r, c, "result has no summary"
	}
	for _, id := range notes {
		if !slices.ContainsFunc(r.Notes, func(a NoteAck) bool { return a.ID == id && strings.TrimSpace(a.Response) != "" }) {
			return r, c, fmt.Sprintf("steering note %s is not acknowledged", id)
		}
	}
	if len(r.Actions) == 0 && strings.TrimSpace(r.Idle) == "" {
		return r, c, "result lists no actions and gives no idle reason"
	}
	for _, a := range r.Actions {
		if strings.TrimSpace(a.Reason) == "" {
			return r, c, fmt.Sprintf("action %q on %s has no reason", a.Command, a.Job)
		}
		if logs(a.Command) && !slices.Contains(logged, Logged{a.Command, jobOf(a)}) {
			return r, c, fmt.Sprintf("action %q on %s is not in the event log", a.Command, a.Job)
		}
	}
	for _, l := range logged {
		if !slices.ContainsFunc(r.Actions, func(a Did) bool { return a.Command == l.Command && jobOf(a) == l.Job }) {
			c.Unreported = append(c.Unreported, l)
		}
	}
	return r, c, ""
}

// jobOf is the job an action names, as LoggedOf has it: none for goal-level commands and concerns.
func jobOf(a Did) string {
	if a.Command == "concern" || a.Command == "goal done" {
		return ""
	}
	return a.Job
}

// logs reports whether LoggedOf sees a command, so a result claiming it must have it logged.
func logs(cmd string) bool {
	switch cmd {
	case "job new", "job ready", "job retry", "job supersede", "concern", "goal done":
		return true
	}
	return false
}
