// Package ticket parses, edits and stores rotor tickets: markdown files with YAML frontmatter under
// .scratch/<job>-<NNNNN>/issues/<NN>-<slug>.md.
package ticket

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Status is a place in the state machine. Jobs move through all of them (see
// internal/job); a ticket, one item of its job's checklist, is only ever draft, ready or
// done (TicketStatuses).
type Status string

// Statuses, in board order.
const (
	Draft      Status = "draft"
	Ready      Status = "ready"
	InProgress Status = "in-progress"
	NeedsInput Status = "needs-input"
	Grading    Status = "grading"
	Merging    Status = "merging"
	Done       Status = "done"
	Failed     Status = "failed"
)

// Statuses lists every status in board order: the statuses a job can be in.
var Statuses = []Status{Draft, Ready, InProgress, NeedsInput, Grading, Merging, Done, Failed}

// TicketStatuses lists the statuses a ticket can be in.
var TicketStatuses = []Status{Draft, Ready, Done}

// LegacyStatuses are the active statuses of the per-ticket lifecycle rotor had before jobs
// became the unit of work. A ticket file still in one loads with that status (see Ticket.Legacy),
// and the board and rotor doctor refuse to start while any does (CheckLegacy).
var LegacyStatuses = []Status{InProgress, NeedsInput, Grading, LegacyReview}

// LegacyReview is Merging's old name. A spec still saying it loads as Merging (Canonical), event
// log entries written before the rename keep it, and a ticket file in it is a legacy ticket.
const LegacyReview Status = "review"

// Valid reports whether s is a known status.
func (s Status) Valid() bool { return slices.Contains(Statuses, s) }

// Canonical returns s under its current name: Merging for LegacyReview, s itself otherwise. Code
// that reads a status written before the rename (an old spec, an old event) compares its
// Canonical form.
func (s Status) Canonical() Status {
	if s == LegacyReview {
		return Merging
	}
	return s
}

// legacyFields are per-ticket lifecycle fields rotor no longer reads. A ticket file that still has
// them loads, and they are dropped the next time the ticket is written.
var legacyFields = []string{"attempts", "worker", "branch", "worktree", "pr"}

// ID identifies a ticket as <job serial>/<ticket number>, e.g. 00001/04.
type ID struct {
	Job    int
	Number int
}

func (id ID) String() string {
	if id.IsJob() {
		return fmt.Sprintf("%05d", id.Job)
	}
	return fmt.Sprintf("%05d/%02d", id.Job, id.Number)
}

// JobID is the ID that names job serial itself rather than one of its tickets: number 00.
// The reconciler uses it to plan, back off and log job actions beside ticket ones. It prints
// as the bare serial, the way job events name a job.
func JobID(serial int) ID { return ID{Job: serial} }

// IsJob reports whether id names a job itself (JobID) rather than a ticket.
func (id ID) IsJob() bool { return id.Number == 0 }

// Less orders IDs by job, then number.
func (id ID) Less(o ID) bool {
	if id.Job != o.Job {
		return id.Job < o.Job
	}
	return id.Number < o.Number
}

// MarshalText implements encoding.TextMarshaler.
func (id ID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

var (
	fullIDRe  = regexp.MustCompile(`^(\d{1,5})/(\d{1,2})$`)
	localIDRe = regexp.MustCompile(`^\d{1,2}$`)
)

// ParseID parses a full ticket ID such as "00001/04" or "1/4".
func ParseID(s string) (ID, error) {
	m := fullIDRe.FindStringSubmatch(s)
	if m == nil {
		return ID{}, fmt.Errorf("invalid ticket id %q: want <NNNNN>/<NN>", s)
	}
	f, _ := strconv.Atoi(m[1])
	n, _ := strconv.Atoi(m[2])
	return ID{Job: f, Number: n}, nil
}

// parseRef parses a blocked_by entry: a ticket number in job, or a full ID.
func parseRef(job int, s string) (ID, error) {
	if localIDRe.MatchString(s) {
		n, _ := strconv.Atoi(s)
		return ID{Job: job, Number: n}, nil
	}
	return ParseID(s)
}

// Ticket is one parsed ticket file. Edits go through the setters, which keep the frontmatter's
// order, styles and comments; an unedited ticket marshals back to its original bytes.
type Ticket struct {
	ID      ID
	JobSlug string
	Slug    string
	Path    string

	Title     string
	Status    Status
	BlockedBy []ID
	Touches   []string

	// RaisedBy and RaisedBranch are set on a concern (a ticket of the concern inbox): the job
	// or ticket whose agent raised it, as <NNNNN> or <NNNNN>/<NN>, and that agent's branch.
	RaisedBy     string
	RaisedBranch string

	// Body is everything after the closing frontmatter delimiter.
	Body []byte

	fm    *Frontmatter
	raw   []byte
	dirty bool
}

type fields struct {
	Title     string   `yaml:"title"`
	Status    string   `yaml:"status"`
	BlockedBy []string `yaml:"blocked_by"`
	Touches   []string `yaml:"touches"`

	RaisedBy     string `yaml:"raised_by"`
	RaisedBranch string `yaml:"raised_branch"`
}

// Parse parses ticket file data. id and the slugs come from the file's location (see Store).
//
// Files from the per-ticket lifecycle still load: a failed ticket loads as ready, a ticket in one
// of the LegacyStatuses keeps it (Legacy reports it), and the legacy fields (attempts, worker,
// branch, worktree, pr) are ignored and dropped when the ticket is next written.
func Parse(id ID, jobSlug, slug, path string, data []byte) (*Ticket, error) {
	fm, body, err := ParseFrontmatter(data)
	if err != nil {
		return nil, err
	}
	var f fields
	if err := fm.Decode(&f); err != nil {
		return nil, err
	}
	t := &Ticket{
		ID: id, JobSlug: jobSlug, Slug: slug, Path: path,
		Title: f.Title, Status: Status(f.Status), Touches: f.Touches,
		RaisedBy: f.RaisedBy, RaisedBranch: f.RaisedBranch,
		Body: body, fm: fm, raw: data,
	}
	if t.Title == "" {
		t.Title = slug
	}
	for _, k := range legacyFields {
		fm.Delete(k)
	}
	switch {
	case t.Status == Failed:
		t.SetStatus(Ready)
	case !slices.Contains(TicketStatuses, t.Status) && !t.Legacy():
		return nil, fmt.Errorf("frontmatter: status %q: want one of %v", f.Status, TicketStatuses)
	}
	for _, ref := range f.BlockedBy {
		bid, err := parseRef(id.Job, ref)
		if err != nil {
			return nil, fmt.Errorf("frontmatter: blocked_by: %w", err)
		}
		t.BlockedBy = append(t.BlockedBy, bid)
	}
	return t, nil
}

// Marshal returns the ticket file's bytes.
func (t *Ticket) Marshal() ([]byte, error) {
	if !t.dirty {
		return t.raw, nil
	}
	return t.fm.Render(t.Body)
}

// SetStatus sets the status field.
func (t *Ticket) SetStatus(s Status) {
	t.Status = s
	t.fm.SetPlain("status", string(s))
	t.dirty = true
}

// Legacy reports whether t is still in one of the LegacyStatuses of the per-ticket lifecycle.
func (t *Ticket) Legacy() bool { return slices.Contains(LegacyStatuses, t.Status) }

// SetBody replaces everything after the frontmatter.
func (t *Ticket) SetBody(b []byte) { t.Body = b; t.dirty = true }

// AppendSection appends a "## heading" section holding text to the end of the body.
func (t *Ticket) AppendSection(heading, text string) { t.SetBody(WithSection(t.Body, heading, text)) }

// WithSection returns body with a "## heading" section holding text appended to its end.
func WithSection(body []byte, heading, text string) []byte {
	body = bytes.TrimRight(body, "\n")
	var buf bytes.Buffer
	buf.Write(body)
	if len(body) > 0 {
		buf.WriteString("\n\n")
	}
	fmt.Fprintf(&buf, "## %s\n\n%s\n", heading, strings.TrimSpace(text))
	return buf.Bytes()
}
