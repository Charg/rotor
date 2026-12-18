package director

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/goal"
)

// Kind is what a director action does.
type Kind string

// Director actions, which reconcile.Decide plans from PlanGoal.
const (
	// Tick starts a director tick for the goal: a fresh, short-lived agent (Ticker.Start).
	Tick Kind = "tick"
	// Collect reads the result of a tick whose agent finished its turn or exited, writes its record
	// and closes its terminal (Ticker.Collect).
	Collect Kind = "tick-collect"
	// Measure starts the goal's measure at the default branch's head (Measurer.Start).
	Measure Kind = "measure"
	// Hold moves the goal active → held with Action.Hold; an escalation follows from the event.
	Hold Kind = "goal-hold"
	// Warn logs the budget warning (WarnDetail) once; an escalation follows from the event.
	Warn Kind = "goal-warn"
)

// Action is one thing a pass does for one goal.
type Action struct {
	Kind     Kind
	Goal     string
	Triggers []Trigger // Tick: what woke it
	Retry    bool      // Tick: the one retry of a failed tick, with its triggers
	Head     string    // Measure: the commit to measure
	Hold     goal.Hold // Hold
	Reason   string
}

func (a Action) String() string {
	s := string(a.Kind) + " " + a.Goal
	if a.Retry {
		s += " retry"
	}
	if a.Reason != "" {
		s += " (" + a.Reason + ")"
	}
	return s
}

// StartsAgent reports whether the action starts an agent, which a pause or the account hold holds
// back: only a Tick.
func (a Action) StartsAgent() bool { return a.Kind == Tick }

// TriggerKind is why a tick wakes.
type TriggerKind string

// Wake triggers.
const (
	QueueLow     TriggerKind = "queue-low"     // fewer ready goal jobs than queue_depth
	JobDone      TriggerKind = "job-done"      // a goal job merged (done)
	JobFailed    TriggerKind = "job-failed"    // a goal job failed
	JobSentBack  TriggerKind = "job-sent-back" // review → in-progress on a goal job
	JobConcern   TriggerKind = "job-concern"   // a goal job raised a concern
	MeasureMoved TriggerKind = "measure"       // the measure changed after a merge
	Started      TriggerKind = "started"       // the goal has had no tick yet
)

// Trigger is one wake trigger, from the event log or the goal's facts.
type Trigger struct {
	Kind TriggerKind `json:"kind"`
	Job  string      `json:"job,omitempty"`
	At   time.Time   `json:"at"`
	Note string      `json:"note,omitempty"`
}

func (t Trigger) String() string {
	s := string(t.Kind)
	if t.Job != "" {
		s += " " + t.Job
	}
	if t.Note != "" {
		s += ": " + t.Note
	}
	return s
}

// TickState is where the goal's last tick is: its record (TickPath) joined with its terminal.
type TickState string

// Tick states.
const (
	TickNone    TickState = ""        // no tick yet
	TickRunning TickState = "running" // its agent is starting or at work
	TickEnded   TickState = "ended"   // its agent finished its turn or exited: the result is to be read
	TickDone    TickState = "done"    // it wrote a usable result
	TickFailed  TickState = "failed"  // it ended without a usable result
	TickRefused TickState = "refused" // it ended on an account refusal (limit.Check): no retry spent
)

// LastTick is the goal's last tick, from its record and the core.
type LastTick struct {
	N        int
	State    TickState
	Retry    bool // it was itself the retry
	Started  time.Time
	Ended    time.Time
	Triggers []Trigger
	// Since is when its triggers were taken from: the next tick's pending triggers are the events
	// after it. A retry keeps the failed tick's.
	Since time.Time
}

// Facts is what Observe gathers for one goal so PlanGoal stays pure.
type Facts struct {
	Slug   string
	Goal   goal.Frontmatter
	Spend  float64 // live: every goal job's and tick's sessions (cost.GoalSpend)
	Warned bool    // the budget warning at this budget.total is in the event log
	// Ready counts the goal's ready jobs; Created the jobs its ticks created.
	Ready, Created int
	// Share is the goal's worker share (goal.Shares), the default queue depth.
	Share int
	// Pending are the wake triggers the event log has for the goal since LastTick.Since.
	Pending []Trigger
	// Resumed is when the goal last went active (started or resumed): the stop triggers count only
	// what happened after it, so a resumed goal isn't held again for what held it.
	Resumed time.Time
	// FailStreak counts the goal's jobs that failed since one last went done, after Resumed.
	FailStreak int
	// DoneSinceBest and SpendSinceBest are the goal jobs merged and the dollars of sessions started
	// since the measure last reached a new best, or Resumed when later.
	DoneSinceBest  int
	SpendSinceBest float64
	Measures       []goal.Point // oldest first, err points included
	Head           string       // the measure repo's default branch head
	Measuring      bool         // a measure run is live or starting
	Last           LastTick
	// Paused is set while rotor is paused or the account hold holds: no tick starts.
	Paused     bool
	Now        time.Time
	Quiet, Gap time.Duration
}

// Wait is a goal's tick held back, for the board ("tick settling: job-done").
type Wait struct {
	Goal  string    `json:"goal"`
	Until time.Time `json:"until,omitzero"`
	// Paused is set when only a pause or the account hold keeps the tick back.
	Paused bool   `json:"paused,omitempty"`
	Reason string `json:"reason"`
}

// Decision is PlanGoal's result.
type Decision struct {
	Actions []Action
	Waiting []Wait
}

// Stop thresholds when goal.md's stop and max_jobs leave them 0 (negative turns one off).
const (
	DefaultFailures  = 3
	DefaultStallJobs = 5
	DefaultMaxJobs   = 50
	// DefaultWarn is budget.warn's default: the fraction of budget.total that warns.
	DefaultWarn = 0.8
)

// PlanGoal decides what a pass does for one goal (see the package doc): a tick that ended is
// collected first; then, for an active goal, stop triggers (never delayed, even while a tick
// runs), a measure after a merge moved the head, and a tick once triggers have settled.
func PlanGoal(f Facts) Decision {
	var d Decision
	if f.Last.State == TickEnded {
		d.Actions = append(d.Actions, Action{Kind: Collect, Goal: f.Slug, Reason: fmt.Sprintf("tick %d ended", f.Last.N)})
	}
	if f.Goal.Status != goal.Active {
		return d
	}
	quiet, gap := or(f.Quiet, config.DefaultDirectorQuiet), or(f.Gap, config.DefaultDirectorGap)
	hold := func(h goal.Hold, why string) Decision {
		d.Actions = append(d.Actions, Action{Kind: Hold, Goal: f.Slug, Hold: h, Reason: why})
		return d
	}
	// 1. Stop triggers.
	if b := f.Goal.Budget.Total; b > 0 && f.Spend >= b {
		return hold(goal.HoldBudget, fmt.Sprintf("spent $%.2f of $%.2f", f.Spend, b))
	}
	if prev, last, ok := lastTwo(f.Measures); ok && Score(last) < Score(prev) && last.TS.After(f.Resumed) {
		return hold(goal.HoldRegressed, fmt.Sprintf("measure fell from %s to %s at %s", prev, last, short(last.Head)))
	}
	if n := orInt(f.Goal.Stop.Failures, DefaultFailures); n > 0 && f.FailStreak >= n {
		return hold(goal.HoldFailures, fmt.Sprintf("%d goal jobs failed in a row", f.FailStreak))
	}
	if f.Goal.Measure != nil {
		if n := orInt(f.Goal.Stop.StallJobs, DefaultStallJobs); n > 0 && f.DoneSinceBest >= n {
			return hold(goal.HoldStalled, fmt.Sprintf("no measure progress in %d merged jobs", f.DoneSinceBest))
		}
		if x := orF(f.Goal.Stop.StallDollars, f.Goal.Budget.Total/4); x > 0 && f.SpendSinceBest >= x {
			return hold(goal.HoldStalled, fmt.Sprintf("no measure progress in $%.2f", f.SpendSinceBest))
		}
	}
	if c := orInt(f.Goal.MaxJobs, DefaultMaxJobs); c > 0 && f.Created >= c && f.Ready == 0 && len(f.Pending) > 0 {
		return hold(goal.HoldJobCap, fmt.Sprintf("created %d of %d jobs and has none ready", f.Created, c))
	}
	if b := f.Goal.Budget.Total; b > 0 && !f.Warned && f.Spend >= b*orF(f.Goal.Budget.Warn, DefaultWarn) {
		d.Actions = append(d.Actions, Action{Kind: Warn, Goal: f.Slug, Reason: WarnDetail(f.Spend, b)})
	}
	// 2. Measure the default branch's head after a merge moved it (no agent: not paused).
	if f.Goal.Measure != nil && f.Head != "" && !f.Measuring && !measured(f.Measures, f.Head) && f.Last.State != TickNone {
		d.Actions = append(d.Actions, Action{Kind: Measure, Goal: f.Slug, Head: f.Head})
	}
	// 3. Ticks.
	switch f.Last.State {
	case TickRunning, TickEnded:
		return d
	case TickFailed:
		if f.Last.Retry {
			return hold(goal.HoldTickFailed, fmt.Sprintf("tick %d failed after a retry", f.Last.N))
		}
		return tick(d, f, f.Last.Triggers, true, fmt.Sprintf("retrying tick %d", f.Last.N))
	case TickRefused:
		// The account hold decides when it may run again: the same triggers, no retry spent.
		return tick(d, f, f.Last.Triggers, f.Last.Retry, fmt.Sprintf("tick %d was refused", f.Last.N))
	}
	triggers := slices.Clone(f.Pending)
	if f.Last.State == TickNone {
		triggers = append(triggers, Trigger{Kind: Started, At: f.Now})
	}
	if depth := orInt(f.Goal.QueueDepth, max(1, f.Share)); f.Ready < depth {
		triggers = append(triggers, Trigger{Kind: QueueLow, At: f.Now, Note: fmt.Sprintf("%d ready of %d", f.Ready, depth)})
	}
	if moved, at := measureMoved(f.Measures, f.Last.Started); moved {
		triggers = append(triggers, Trigger{Kind: MeasureMoved, At: at})
	}
	if len(triggers) == 0 {
		return d
	}
	// A queue that is merely low doesn't keep firing: it wakes a tick only when something happened
	// since the last one, or there never was one.
	if onlyQueueLow(triggers) && f.Last.State != TickNone {
		return d
	}
	var latest time.Time
	for _, t := range triggers {
		if t.Kind != QueueLow && t.At.After(latest) {
			latest = t.At
		}
	}
	if until := latest.Add(quiet); f.Now.Before(until) && f.Last.State != TickNone {
		d.Waiting = append(d.Waiting, Wait{Goal: f.Slug, Until: until, Reason: "tick settling: " + kinds(triggers)})
		return d
	}
	if until := f.Last.Ended.Add(gap); f.Now.Before(until) {
		d.Waiting = append(d.Waiting, Wait{Goal: f.Slug, Until: until, Reason: "tick waits out the gap: " + kinds(triggers)})
		return d
	}
	return tick(d, f, triggers, false, "")
}

func tick(d Decision, f Facts, triggers []Trigger, retry bool, why string) Decision {
	if f.Paused {
		d.Waiting = append(d.Waiting, Wait{Goal: f.Slug, Paused: true, Reason: "paused or limited: a tick would start an agent"})
		return d
	}
	d.Actions = append(d.Actions, Action{Kind: Tick, Goal: f.Slug, Triggers: triggers, Retry: retry, Reason: why})
	return d
}

// WarnDetail is the event detail of a goal's budget warning, "budget warning: spent $85.00 of
// $100.00"; Warned reads it back.
func WarnDetail(spend, total float64) string {
	return fmt.Sprintf("%s spent $%.2f of $%.2f", WarnPrefix, spend, total)
}

// WarnPrefix starts a budget warning's event detail.
const WarnPrefix = "budget warning:"

func onlyQueueLow(ts []Trigger) bool {
	for _, t := range ts {
		if t.Kind != QueueLow {
			return false
		}
	}
	return true
}

// measureMoved reports whether a usable measure point after since differs from the usable one
// before it, and when.
func measureMoved(ps []goal.Point, since time.Time) (bool, time.Time) {
	var prev *goal.Point
	for i := range ps {
		p := &ps[i]
		if p.Err != "" {
			continue
		}
		if p.TS.After(since) && prev != nil && Score(*p) != Score(*prev) {
			return true, p.TS
		}
		prev = p
	}
	return false, time.Time{}
}

func lastTwo(ps []goal.Point) (goal.Point, goal.Point, bool) {
	var ok []goal.Point
	for _, p := range ps {
		if p.Err == "" {
			ok = append(ok, p)
		}
	}
	if len(ok) < 2 {
		return goal.Point{}, goal.Point{}, false
	}
	return ok[len(ok)-2], ok[len(ok)-1], true
}

func measured(ps []goal.Point, head string) bool {
	return slices.ContainsFunc(ps, func(p goal.Point) bool { return p.Head == head })
}

// Score is a measure point's progress: passing/total, or the bare number.
func Score(p goal.Point) float64 {
	if p.Total > 0 {
		return p.Passing / p.Total
	}
	return p.Passing
}

// Best is the first usable point that reached the highest score; ok is false with none.
func Best(ps []goal.Point) (best goal.Point, ok bool) {
	for _, p := range ps {
		if p.Err == "" && (!ok || Score(p) > Score(best)) {
			best, ok = p, true
		}
	}
	return best, ok
}

func kinds(ts []Trigger) string {
	var out []string
	for _, t := range ts {
		if !slices.Contains(out, string(t.Kind)) {
			out = append(out, string(t.Kind))
		}
	}
	return strings.Join(out, ", ")
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func orInt(n, def int) int {
	if n != 0 {
		return n
	}
	return def
}

func orF(x, def float64) float64 {
	if x != 0 {
		return x
	}
	return def
}
