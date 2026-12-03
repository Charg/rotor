package hc

import "time"

// Terminal states.
const (
	StateLive     = "live"
	StateFinished = "finished"
)

// Status words a program reports (OSC 7501). The core passes them through untranslated.
const (
	StatusIdle    = "idle"
	StatusWorking = "working"
	StatusDone    = "done" // finished a turn while nobody was looking; the app turns it into idle
	StatusBlocked = "blocked"
	StatusError   = "error"
)

// Blocked kinds: why a blocked program needs a person.
const (
	BlockedPermission = "permission"
	BlockedQuestion   = "question"
	BlockedAuth       = "auth"
)

// Terminal is one core terminal, live or finished. Fields rotor doesn't use are left out; the full
// shape is `hc schema` (components.schemas.Terminal).
type Terminal struct {
	// Address is the terminal's permanent id on its core, e.g. "t7" ("machine/t7" for another
	// machine's).
	Address   string            `json:"address"`
	Name      string            `json:"name,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	Argv      []string          `json:"argv,omitempty"`
	Cwd       string            `json:"cwd,omitempty"`
	State     string            `json:"state"`
	Parent    string            `json:"parent,omitempty"`
	PID       int               `json:"pid,omitempty"`
	Keep      bool              `json:"keep,omitempty"`
	CreatedMS int64             `json:"created_ms,omitempty"`

	// Status is the program's own word for what it's doing; nil if it never said, or after exit.
	Status *Status `json:"status,omitempty"`
	// StatusMS is when Status last changed (ms since the epoch); 0 if it never said.
	StatusMS int64 `json:"status_ms,omitempty"`
	// Reported is whether the program ever sent a status report.
	Reported bool `json:"reported,omitempty"`
	// Turn goes up each time the status leaves working.
	Turn  uint64 `json:"turn,omitempty"`
	Title string `json:"title,omitempty"`

	ExitCode   *int   `json:"exit_code,omitempty"`
	Signal     *int   `json:"signal,omitempty"`
	Reason     string `json:"reason,omitempty"`
	FinishedMS int64  `json:"finished_ms,omitempty"`

	// FirstMessage is set on template launches: whether the task went in.
	FirstMessage *FirstMessage `json:"first_message,omitempty"`
}

// Live reports whether the terminal's program is still running.
func (t Terminal) Live() bool { return t.State == StateLive }

// Label returns the value of label k, or "".
func (t Terminal) Label(k string) string { return t.Labels[k] }

// HasLabels reports whether t carries every label in want.
func (t Terminal) HasLabels(want map[string]string) bool {
	for k, v := range want {
		if got, ok := t.Labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// StatusSince is when the status last changed, or the zero time if it never reported one.
func (t Terminal) StatusSince() time.Time {
	if t.StatusMS == 0 {
		return time.Time{}
	}
	return time.UnixMilli(t.StatusMS)
}

// Status is one status record, in the program's own words.
type Status struct {
	State string `json:"state"`
	App   string `json:"app,omitempty"`
	// Kind is permission, question or auth (blocked only, when the program said).
	Kind  string `json:"kind,omitempty"`
	Msg   string `json:"msg,omitempty"`
	Title string `json:"title,omitempty"`
	// Progress is 0..100 when the program said.
	Progress *int `json:"progress,omitempty"`
}

// FirstMessage reports whether a template's first message was sent.
type FirstMessage struct {
	Sent   bool   `json:"sent"`
	Reason string `json:"reason,omitempty"`
}

// Hello is the reply to the hello handshake.
type Hello struct {
	Generation int      `json:"generation"`
	Version    string   `json:"version"`
	Core       CoreInfo `json:"core"`
	Methods    []string `json:"methods"`
	Features   []string `json:"features"`
}

// CoreInfo identifies a core.
type CoreInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ServerStatus is the reply to server.status.
type ServerStatus struct {
	Core     CoreInfo `json:"core"`
	Version  string   `json:"version"`
	PID      int      `json:"pid"`
	UptimeMS int64    `json:"uptime_ms"`
	Live     int      `json:"live"`
	Finished int      `json:"finished"`
}

// Size is a terminal size in cells.
type Size struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// RunParams starts a program in a new terminal. Client.Run always sends no_parent: a terminal
// started from inside another (the board runs in one) would otherwise become its child, die with
// it and get notes typed into it.
type RunParams struct {
	// Argv is the program and its arguments, or a template name and its task.
	Argv []string `json:"argv,omitempty"`
	// Line is a shell line instead of Argv.
	Line string `json:"line,omitempty"`
	Cwd  string `json:"cwd,omitempty"`
	// Env is set on top of the core's environment. An empty value blanks a variable.
	Env    map[string]string `json:"env,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	// Name must be unique among live terminals: 1-32 of a-z 0-9 - _ .
	Name string `json:"name,omitempty"`
	// Keep replaces a lost program with a shell in place.
	Keep bool  `json:"keep,omitempty"`
	Size *Size `json:"size,omitempty"`
}

// SendParams pastes text into a terminal and presses Enter. There is deliberately no force flag:
// rotor never types into a blocked program.
type SendParams struct {
	Terminal string `json:"terminal"`
	Text     string `json:"text"`
	// If types only when the status is exactly this word ("idle" or "working"); otherwise the call
	// fails with KindStatusMismatch.
	If string `json:"if,omitempty"`
	// Wait then waits for the turn this send started.
	Wait bool `json:"wait,omitempty"`
	// Timeout is the wait's check-in time in seconds (0: the core's default).
	Timeout float64 `json:"timeout,omitempty"`
}

// SendResult reports what a send observed.
type SendResult struct {
	// Started is whether it went working within a few seconds; nil when it doesn't report status.
	Started *bool `json:"started"`
	// Status is the status word when the text went in ("" if it never said).
	Status string      `json:"status,omitempty"`
	Turn   uint64      `json:"turn"`
	Wait   *WaitResult `json:"wait,omitempty"`
}

// KeysResult reports the state after pressing keys.
type KeysResult struct {
	Status string `json:"status,omitempty"`
	Turn   uint64 `json:"turn"`
}

// InterruptResult reports what an interrupt observed.
type InterruptResult struct {
	Key string `json:"key"`
	// Outcome is stopped, exited, still_working or unknown.
	Outcome string `json:"outcome"`
}

// ReadResult is a terminal's text.
type ReadResult struct {
	Text string `json:"text"`
	// Complete is false when part of what was asked for may be missing.
	Complete bool `json:"complete"`
	// How is screen, history or stitched.
	How string `json:"how"`
	// Why is set when only the screen was read: working, blocked or error.
	Why string `json:"why,omitempty"`
}

// WaitParams waits until a terminal stops working, exits, or prints Output.
type WaitParams struct {
	Terminal string `json:"terminal"`
	// Output ends the wait when output printed after it started contains this text.
	Output string `json:"output,omitempty"`
	// Timeout is the check-in time in seconds (0: the core's default, 180).
	Timeout float64 `json:"timeout,omitempty"`
}

// Wait reasons.
const (
	WaitStatus     = "status"
	WaitExit       = "exit"
	WaitOutput     = "output"
	WaitTimeout    = "timeout"
	WaitNotStarted = "not_started"
	WaitMessage    = "message"
)

// WaitResult reports how a wait ended. Ended is false on a timeout check-in.
type WaitResult struct {
	Terminal string `json:"terminal"`
	Ended    bool   `json:"ended"`
	Reason   string `json:"reason"`
	Status   string `json:"status,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Signal   *int   `json:"signal,omitempty"`
	Turn     uint64 `json:"turn"`
}

// ListParams filters terminal.list.
type ListParams struct {
	// All includes finished terminals.
	All bool `json:"all,omitempty"`
	// Labels keeps only terminals carrying all of these.
	Labels map[string]string `json:"labels,omitempty"`
}

// SubscribeParams filters events.subscribe. Empty fields match everything.
type SubscribeParams struct {
	Labels   map[string]string `json:"labels,omitempty"`
	Terminal string            `json:"terminal,omitempty"`
}
