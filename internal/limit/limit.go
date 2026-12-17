// Package limit is the account hold: state/limited, raised when one of the project's agents stops
// on an API refusal (cost.Refusal) that says the shared Claude account can't take more requests
// for now: a usage limit, server throttling or an expired login. While it holds, the reconciler
// starts no agent (no dispatch, redispatch, grader, reviewer or judge), as when paused. Like
// internal/pause it is a plain file the reconciler reads every pass, so `rotor limit` reads it and
// `rotor resume` clears it while a board runs.
//
// A limit hold lifts a fixed usage_limit_backoff after the refusal, a throttle hold after
// throttle_backoff, and an auth hold only when a person runs `rotor resume`. Raising, raising
// again and clearing are event-log entries (Raise, Clear's callers); mgmt hears of a limit hold once
// per rateLimitType (State.Escalated) and of every auth hold (ParseEscalation).
package limit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// File is the hold, relative to the project's data directory.
const File = home.State + "/limited"

// Path is the hold under data.
func Path(data string) string { return filepath.Join(data, File) }

// Default backoffs (config's usage_limit_backoff and throttle_backoff).
const (
	DefaultLimitBackoff    = time.Hour
	DefaultThrottleBackoff = 5 * time.Minute
)

// Backoff is how long a hold of each kind lasts after the refusal that raised it.
type Backoff struct {
	Limit, Throttle time.Duration
}

// BackoffFor is cfg's backoffs (usage_limit_backoff, throttle_backoff).
func BackoffFor(cfg config.Config) Backoff {
	return Backoff{Limit: cfg.UsageLimitBackoff, Throttle: cfg.ThrottleBackoff}
}

// Agent is an agent a refusal interrupted.
type Agent struct {
	Terminal string `json:"terminal"`
	// Role is the terminal's role label: worker, grader, reviewer or judge.
	Role string `json:"role"`
	// Job is the job's serial (NNNNN).
	Job string `json:"job,omitempty"`
	// Subject is what a grader judges (its hc.LabelGrades) or a reviewer's name (hc.LabelReviewer).
	Subject string `json:"subject,omitempty"`
	Session string `json:"session,omitempty"`
	// Turn is the terminal's turn that ended on the refusal; for a resumed agent, the turn its
	// resume note (or its replacement's prompt) went in at.
	Turn uint64 `json:"turn"`
	// Sending marks an interrupted agent whose resume note is going out: a restart never sends
	// it twice (Resume).
	Sending bool `json:"sending,omitempty"`
	// Watch is where a resumed agent stands (State.Resumed): "" while rotor waits for its next idle
	// turn, WatchBricked once that turn ended poisoned and it waits to be replaced, WatchGaveUp
	// once a replacement broke too and mgmt was told.
	Watch string `json:"watch,omitempty"`
	// Replaced is set on the replacement of a bricked agent: another poisoned turn gives up.
	Replaced bool `json:"replaced,omitempty"`
}

// Where a resumed agent stands (Agent.Watch).
const (
	WatchBricked = "bricked"
	WatchGaveUp  = "gave-up"
)

func (a Agent) String() string {
	s := a.Role + " " + a.Terminal
	switch {
	case a.Subject != "" && a.Role == hc.RoleGrader:
		s += " for " + a.Subject
	case a.Subject != "" && a.Subject != a.Role:
		s += " (" + a.Subject + ") of " + a.Job
	case a.Job != "":
		s += " of " + a.Job
	}
	return s
}

// State is the hold. Kind is "" when no hold is up: the file then only keeps Escalated.
type State struct {
	Kind cost.RefusalKind `json:"kind,omitempty"`
	// RateLimitType is the usage limit's quotaLimits.rateLimitType, when the refusal had one.
	RateLimitType string `json:"rate_limit_type,omitempty"`
	// Seen is when rotor saw the latest refusal of the hold.
	Seen time.Time `json:"seen,omitzero"`
	// Lifts is when the hold lifts; zero for an auth hold, which only rotor resume clears.
	Lifts time.Time `json:"lifts,omitzero"`
	// Interrupted are the agents whose turn ended on a refusal while it was up.
	Interrupted []Agent `json:"interrupted,omitempty"`
	// Resumed are the agents told to carry on once the hold lifted (Resume), watched until their
	// next idle turn (Check): a poisoned one is replaced once (Bricked, Replaced).
	Resumed []Agent `json:"resumed,omitempty"`
	// Escalated are the rateLimitTypes ("" for a limit without one) mgmt has heard about. It
	// survives the hold being lowered and raised again; rotor resume resets it.
	Escalated []string `json:"escalated,omitempty"`
}

// Up reports whether a hold is raised (it may be past its lift time).
func (s State) Up() bool { return s.Kind != "" }

// Holds reports whether the hold stops agents starting at now: it is up and, unless it is an
// auth hold, not past its lift time.
func (s State) Holds(now time.Time) bool {
	return s.Up() && (s.Lifts.IsZero() || now.Before(s.Lifts))
}

// What names the hold: "usage limit (five_hour)", "server throttling", "expired login".
func (s State) What() string { return describe(s.Kind, s.RateLimitType) }

func describe(kind cost.RefusalKind, typ string) string {
	switch kind {
	case cost.RefusalLimit:
		if typ != "" {
			return "usage limit (" + typ + ")"
		}
		return "usage limit"
	case cost.RefusalThrottle:
		return "server throttling"
	case cost.RefusalAuth:
		return "expired login"
	}
	return string(kind)
}

// Until says when the hold lifts: "lifts at 15:04", "until rotor resume".
func (s State) Until() string {
	if s.Lifts.IsZero() {
		return "until rotor resume"
	}
	return "lifts at " + s.Lifts.Local().Format("2006-01-02 15:04")
}

func (s State) String() string {
	if !s.Up() {
		if n := len(s.Interrupted); n > 0 {
			s := "s"
			if n == 1 {
				s = ""
			}
			return fmt.Sprintf("no hold; telling %d interrupted agent%s to carry on", n, s)
		}
		return "no hold"
	}
	out := s.What() + " since " + s.Seen.Local().Format("2006-01-02 15:04") + ", " + s.Until()
	if n := len(s.Interrupted); n > 0 {
		names := make([]string, n)
		for i, a := range s.Interrupted {
			names[i] = a.Role + " " + a.Terminal
		}
		out += "; interrupted: " + strings.Join(names, ", ")
	}
	return out
}

// IsHold reports whether a refusal of kind raises the hold: limit, throttle or auth.
func IsHold(kind cost.RefusalKind) bool {
	return kind == cost.RefusalLimit || kind == cost.RefusalThrottle || kind == cost.RefusalAuth
}

// strength orders the hold kinds: a stronger kind replaces a weaker one on a hold that is up.
func strength(kind cost.RefusalKind) int {
	switch kind {
	case cost.RefusalAuth:
		return 3
	case cost.RefusalLimit:
		return 2
	case cost.RefusalThrottle:
		return 1
	}
	return 0
}

// Read returns the hold; the zero State when there is no file.
func Read(data string) (State, error) {
	b, err := os.ReadFile(Path(data))
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		// Still held: whatever made the file meant it.
		return State{Kind: cost.RefusalAuth}, fmt.Errorf("%s: %w", File, err)
	}
	return s, nil
}

// Held reads the hold and reports whether it stops agents starting at now. A hold that can't be
// read holds.
func Held(data string, now time.Time) (State, bool, error) {
	s, err := Read(data)
	return s, s.Holds(now), err
}

// write saves s, only when its content changes: a write under state/ wakes the reconciler.
func write(data string, s State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := Path(data)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Clear lowers the hold at once and forgets what mgmt was told (`rotor resume`), returning the hold
// as it was. The interrupted and resumed agents stay recorded, so they are still told to carry on
// and watched; with none, the file goes. One that isn't raised is fine.
func Clear(data string) (State, error) {
	prev, err := Read(data)
	if err != nil && !prev.Up() {
		return prev, err
	}
	if len(prev.Interrupted) > 0 || len(prev.Resumed) > 0 {
		return prev, write(data, State{Interrupted: prev.Interrupted, Resumed: prev.Resumed})
	}
	if err := os.Remove(Path(data)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return prev, err
	}
	return prev, nil
}

// Event-log details.
const (
	// EventPrefix starts every event-log detail of the hold.
	EventPrefix = "limit: "
	// raisedPrefix starts a raise's detail, extendedPrefix a raise of a hold already up that
	// changed its kind or lift time.
	raisedPrefix   = EventPrefix + "hold raised: "
	extendedPrefix = EventPrefix + "hold raised again: "
	// ClearedPrefix starts the detail rotor resume logs; LoweredPrefix the one rotor logs when it
	// lowers a hold that lifted.
	ClearedPrefix = EventPrefix + "hold cleared"
	LoweredPrefix = EventPrefix + "hold lowered"
	// toldSuffix ends a raise's detail when mgmt is told (ParseEscalation).
	toldSuffix = "; mgmt told"
)

// Raise raises the hold for refusal r, which interrupted agent a, seen at now. A hold that isn't up (or is past its lift time) is raised afresh; one that is up
// keeps the later lift time and the stronger kind (auth > limit > throttle). The agent is added to
// Interrupted (once per terminal). Each change is logged to the event log; a limit hold whose
// rateLimitType mgmt hasn't heard of, and an auth hold, carry toldSuffix, which escalate turns into
// a `rotor: limited` escalation. It reports whether the hold changed. A refusal of a kind that is no
// hold (IsHold) changes nothing.
func Raise(data string, r cost.Refused, a Agent, b Backoff, now time.Time) (bool, error) {
	if !IsHold(r.Kind) {
		return false, nil
	}
	s, err := Read(data)
	if err != nil && !s.Up() {
		return false, err
	}
	prev := s
	prev.Interrupted = slices.Clone(s.Interrupted)
	prev.Escalated = slices.Clone(s.Escalated)
	prev.Resumed = slices.Clone(s.Resumed)
	// Refused again: a resumed agent is interrupted, not watched.
	s.Resumed = slices.DeleteFunc(slices.Clone(s.Resumed), func(o Agent) bool { return o.Terminal == a.Terminal })
	// The backoff runs from when rotor saw the refusal, not when it was written: one found after a
	// restart still holds for a whole backoff, and the resume after it corrects a hold too short.
	seen := now
	lifts := liftTime(r.Kind, seen, b)
	fresh := !s.Holds(now)
	if fresh {
		s.Kind, s.RateLimitType, s.Seen, s.Lifts = r.Kind, r.RateLimitType, seen, lifts
	} else {
		switch {
		case strength(r.Kind) > strength(s.Kind):
			s.Kind, s.RateLimitType = r.Kind, r.RateLimitType
		case r.Kind == s.Kind && r.RateLimitType != "":
			// The latest limit names it: a weekly limit reached under a five-hour one.
			s.RateLimitType = r.RateLimitType
		}
		if seen.After(s.Seen) {
			s.Seen = seen
		}
		switch {
		case s.Kind == cost.RefusalAuth:
			s.Lifts = time.Time{}
		case lifts.After(s.Lifts):
			s.Lifts = lifts
		}
	}
	if i := slices.IndexFunc(s.Interrupted, func(o Agent) bool { return o.Terminal == a.Terminal }); i >= 0 {
		s.Interrupted[i] = a
	} else {
		s.Interrupted = append(s.Interrupted, a)
	}
	tell := false
	switch s.Kind {
	case cost.RefusalAuth:
		tell = fresh || prev.Kind != cost.RefusalAuth
	case cost.RefusalLimit:
		if !slices.Contains(s.Escalated, s.RateLimitType) {
			tell = true
			s.Escalated = append(s.Escalated, s.RateLimitType)
		}
	}
	if reflect.DeepEqual(prev, s) {
		return false, nil
	}
	var detail string
	switch {
	case fresh:
		detail = raisedPrefix + RaiseDetail(s, a, tell)
	case prev.Kind != s.Kind || !prev.Lifts.Equal(s.Lifts) || tell:
		detail = extendedPrefix + RaiseDetail(s, a, tell)
	default:
		detail = EventPrefix + a.String() + " refused too (" + describe(r.Kind, r.RateLimitType) + ")"
	}
	// Log before the hold records Escalated: a failure between the two then tells mgmt again on the
	// next try rather than never.
	if err := logEvent(data, now, detail); err != nil {
		return false, err
	}
	return true, write(data, s)
}

// RaiseDetail is the body of a raise's event detail, after its prefix: the hold's kind and
// rateLimitType, the agent that was refused, when it lifts and, when tell, toldSuffix.
func RaiseDetail(s State, a Agent, tell bool) string {
	what := string(s.Kind)
	if s.RateLimitType != "" {
		what += " (" + s.RateLimitType + ")"
	}
	lifts := "until rotor resume"
	if !s.Lifts.IsZero() {
		lifts = "lifts at " + s.Lifts.UTC().Format(time.RFC3339)
	}
	out := what + "; " + a.String() + " refused; " + lifts
	if tell {
		out += toldSuffix
	}
	return out
}

var escalationPattern = regexp.MustCompile(`^limit: hold raised(?: again)?: (limit|auth)(?: \(([^)]*)\))?; .*; (?:lifts at (\S+)|until rotor resume)` +
	regexp.QuoteMeta(toldSuffix) + `$`)

// Escalation is what a raise that tells mgmt says (ParseEscalation).
type Escalation struct {
	Kind          cost.RefusalKind
	RateLimitType string
	// Lifts is zero for an auth hold.
	Lifts time.Time
}

// ParseEscalation reads an event-log detail Raise wrote for a raise that tells mgmt; ok is false
// for any other detail.
func ParseEscalation(detail string) (Escalation, bool) {
	m := escalationPattern.FindStringSubmatch(detail)
	if m == nil {
		return Escalation{}, false
	}
	e := Escalation{Kind: cost.RefusalKind(m[1]), RateLimitType: m[2]}
	if m[3] != "" {
		e.Lifts, _ = time.Parse(time.RFC3339, m[3])
	}
	return e, true
}

// Ended reports whether detail ends a hold: rotor resume clearing it, or rotor lowering it once it
// lifted.
func Ended(detail string) bool {
	return strings.HasPrefix(detail, ClearedPrefix) || strings.HasPrefix(detail, LoweredPrefix)
}

func logEvent(data string, now time.Time, detail string) error {
	return events.Append(data, events.Event{TS: now.UTC(), Actor: string(ticket.Rotor), Detail: detail})
}

// liftTime is when a hold of kind raised by a refusal seen at seen lifts; zero for auth.
func liftTime(kind cost.RefusalKind, seen time.Time, b Backoff) time.Time {
	switch kind {
	case cost.RefusalLimit:
		return seen.Add(or(b.Limit, DefaultLimitBackoff))
	case cost.RefusalThrottle:
		return seen.Add(or(b.Throttle, DefaultThrottleBackoff))
	}
	return time.Time{}
}

func or(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}
