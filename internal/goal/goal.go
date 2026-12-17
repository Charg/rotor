package goal

import (
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/ticket"
)

// Files of a goal's directory.
const (
	File         = "goal.md"
	NotesFile    = "notes.md"
	SteeringFile = "steering.md"
)

// Status is a goal's state.
type Status string

// Goal statuses.
const (
	// Draft: written by the planner; no ticks until a person starts it.
	Draft Status = "draft"
	// Active: the director ticks on triggers; its ready jobs dispatch.
	Active Status = "active"
	// Held: stopped (Frontmatter.Hold says why); no ticks, running jobs finish.
	Held Status = "held"
	// Confirm: the director proposed done (done = confirm); a person accepts or reopens it.
	Confirm Status = "confirm"
	// Done and Abandoned are final.
	Done      Status = "done"
	Abandoned Status = "abandoned"
)

// Statuses lists every goal status, in board order.
var Statuses = []Status{Draft, Active, Held, Confirm, Done, Abandoned}

// Valid reports whether s is a goal status.
func (s Status) Valid() bool { return slices.Contains(Statuses, s) }

// Final reports whether no rule moves a goal out of s.
func (s Status) Final() bool { return s == Done || s == Abandoned }

// Hold is why a goal is held.
type Hold string

// Hold reasons: each stop trigger, a failed tick, a checkpoint and a person's pause.
const (
	HoldBudget     Hold = "budget"      // spend reached budget.total
	HoldRegressed  Hold = "regressed"   // the measure fell after a merge
	HoldStalled    Hold = "stalled"     // no measure progress in stop.stall_jobs jobs or stop.stall_dollars
	HoldFailures   Hold = "failures"    // stop.failures goal jobs failed in a row
	HoldJobCap     Hold = "job-cap"     // the director created max_jobs jobs
	HoldTickFailed Hold = "tick-failed" // a tick failed twice on the same triggers
	HoldCheckpoint Hold = "checkpoint"  // the director reached a checkpoint
	HoldPaused     Hold = "paused"      // a person or mgmt paused it
)

// Holds lists every hold reason.
var Holds = []Hold{HoldBudget, HoldRegressed, HoldStalled, HoldFailures, HoldJobCap, HoldTickFailed, HoldCheckpoint, HoldPaused}

// Valid reports whether h is a hold reason.
func (h Hold) Valid() bool { return slices.Contains(Holds, h) }

// Who closes a goal (Frontmatter.Done).
const (
	// DoneConfirm: the director proposes done (confirm) and a person accepts. The default.
	DoneConfirm = "confirm"
	// DoneDirector: the director closes the goal on its own judgement.
	DoneDirector = "director"
)

// Measure is how progress is measured: a command run in the measure repo at its default branch's
// head, printing {"passing":N,"total":M} or a bare number.
type Measure struct {
	Command string        `yaml:"command" json:"command"`
	Timeout time.Duration `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	// Hooks runs the repo's setup and teardown around it (default true).
	Hooks *bool `yaml:"hooks,omitempty" json:"hooks,omitempty"`
}

// Budget is the goal's spend limit in dollars: a warning at Warn (a fraction, default 0.8) and a
// hold at Total.
type Budget struct {
	Total float64 `yaml:"total" json:"total"`
	Warn  float64 `yaml:"warn,omitempty" json:"warn,omitempty"`
}

// Stop are the stop triggers' thresholds; zero is the default, a negative value off.
type Stop struct {
	StallJobs    int     `yaml:"stall_jobs,omitempty" json:"stall_jobs,omitempty"`
	StallDollars float64 `yaml:"stall_dollars,omitempty" json:"stall_dollars,omitempty"`
	Failures     int     `yaml:"failures,omitempty" json:"failures,omitempty"`
}

// Frontmatter is goal.md's frontmatter. Status and Hold are state fields only Transition writes;
// Budget.Total changes only through Update (rotor goal budget, a person).
type Frontmatter struct {
	Status Status `yaml:"status" json:"status"`
	Hold   Hold   `yaml:"hold,omitempty" json:"hold,omitempty"`
	// Repo is the project repo the measure runs in, "" the primary.
	Repo    string   `yaml:"repo,omitempty" json:"repo,omitempty"`
	Measure *Measure `yaml:"measure,omitempty" json:"measure,omitempty"`
	// DoneWhen is the done condition: with a measure, an expression over passing and total (Met);
	// without, prose the director and the person judge.
	DoneWhen string `yaml:"done_when" json:"done_when"`
	Budget   Budget `yaml:"budget" json:"budget"`
	// Weight is the goal's share of max_workers against the other goals and ad-hoc jobs (default 1).
	Weight int `yaml:"weight,omitempty" json:"weight,omitempty"`
	// MaxJobs caps the jobs the director may create (default 50).
	MaxJobs int  `yaml:"max_jobs,omitempty" json:"max_jobs,omitempty"`
	Stop    Stop `yaml:"stop,omitempty" json:"stop"`
	// Checkpoints are gates the director stops at (held, HoldCheckpoint) for a person.
	Checkpoints []string `yaml:"checkpoints,omitempty" json:"checkpoints,omitempty"`
	// Model overrides the tick agent's model.
	Model string `yaml:"model,omitempty" json:"model,omitempty"`
	// Done is who closes the goal: DoneConfirm ("" too) or DoneDirector.
	Done string `yaml:"done,omitempty" json:"done,omitempty"`
	// QueueDepth is the target number of ready goal jobs; fewer wakes the director.
	QueueDepth int `yaml:"queue_depth,omitempty" json:"queue_depth,omitempty"`
}

// Goal is one goal directory's goal.md. Edits go through the setters, which keep the frontmatter's
// order, styles and comments; the body is never touched.
type Goal struct {
	Slug string
	Dir  string
	Path string // goal.md
	Frontmatter
	// Body is goal.md after the frontmatter.
	Body []byte

	fm    *ticket.Frontmatter
	raw   []byte
	dirty bool
}

// EventKey is the event log's ticket field for goal slug's events.
func EventKey(slug string) string { return "goal:" + slug }

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// CheckSlug refuses a slug that isn't lowercase letters, digits and dashes.
func CheckSlug(slug string) error {
	if !slugRe.MatchString(slug) {
		return fmt.Errorf("invalid goal slug %q: want lowercase letters, digits and dashes", slug)
	}
	return nil
}

var titleRe = regexp.MustCompile(`(?m)^# +(.+?)\s*$`)

// Title returns goal.md's first "# " heading, or the slug.
func (g *Goal) Title() string {
	if m := titleRe.FindSubmatch(g.Body); m != nil {
		return string(m[1])
	}
	return g.Slug
}

// DoneMode is who closes the goal: DoneConfirm or DoneDirector.
func (g *Goal) DoneMode() string {
	if g.Done == "" {
		return DoneConfirm
	}
	return g.Done
}

// Parse parses goal.md data for goal slug at dir.
func Parse(slug, dir, path string, data []byte) (*Goal, error) {
	fm, body, err := ticket.ParseFrontmatter(data)
	if err != nil {
		return nil, err
	}
	g := &Goal{Slug: slug, Dir: dir, Path: path, Body: body, fm: fm, raw: data}
	if err := fm.Decode(&g.Frontmatter); err != nil {
		return nil, err
	}
	if !g.Status.Valid() {
		return nil, fmt.Errorf("frontmatter: status %q: want one of %v", g.Status, Statuses)
	}
	if g.Hold != "" && !g.Hold.Valid() {
		return nil, fmt.Errorf("frontmatter: hold %q: want one of %v", g.Hold, Holds)
	}
	if g.Done != "" && g.Done != DoneConfirm && g.Done != DoneDirector {
		return nil, fmt.Errorf("frontmatter: done %q: want %s or %s", g.Done, DoneConfirm, DoneDirector)
	}
	if g.Budget.Total < 0 {
		return nil, fmt.Errorf("frontmatter: budget.total %v: want a dollar amount, 0 or more", g.Budget.Total)
	}
	return g, nil
}

// Marshal returns goal.md's bytes. An unedited goal marshals to its original bytes.
func (g *Goal) Marshal() ([]byte, error) {
	if !g.dirty {
		return g.raw, nil
	}
	return g.fm.Render(g.Body)
}

// setStatus sets the status field: only Transition calls it.
func (g *Goal) setStatus(s Status) {
	g.Status = s
	g.fm.SetPlain("status", string(s))
	g.dirty = true
}

// setHold sets the hold field, removing it when h is "": only Transition calls it.
func (g *Goal) setHold(h Hold) {
	g.Hold = h
	if h == "" {
		g.fm.Delete("hold")
	} else {
		g.fm.SetPlain("hold", string(h))
	}
	g.dirty = true
}

// SetBudgetTotal sets budget.total. Call it from an Update's edit (rotor goal budget).
func (g *Goal) SetBudgetTotal(dollars float64) {
	g.Budget.Total = dollars
	g.fm.Sub("budget").SetFloat("total", dollars)
	g.dirty = true
}
