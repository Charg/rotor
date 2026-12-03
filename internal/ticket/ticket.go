// Package ticket parses, edits and stores rotor tickets: markdown files with YAML frontmatter under
// .scratch/<feature>-<NNNNN>/issues/<NN>-<slug>.md.
package ticket

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Status is a ticket's place in the state machine.
type Status string

// Statuses, in board order.
const (
	Draft      Status = "draft"
	Ready      Status = "ready"
	InProgress Status = "in-progress"
	NeedsInput Status = "needs-input"
	Grading    Status = "grading"
	Review     Status = "review"
	Done       Status = "done"
	Failed     Status = "failed"
)

// Statuses lists every status in board order.
var Statuses = []Status{Draft, Ready, InProgress, NeedsInput, Grading, Review, Done, Failed}

// Valid reports whether s is a known status.
func (s Status) Valid() bool { return slices.Contains(Statuses, s) }

// ID identifies a ticket as <feature serial>/<ticket number>, e.g. 00001/04.
type ID struct {
	Feature int
	Number  int
}

func (id ID) String() string {
	if id.IsFeature() {
		return fmt.Sprintf("%05d", id.Feature)
	}
	return fmt.Sprintf("%05d/%02d", id.Feature, id.Number)
}

// FeatureID is the ID that names feature serial itself rather than one of its tickets: number 00.
// The reconciler uses it to plan, back off and log feature actions beside ticket ones. It prints
// as the bare serial, the way feature events name a feature.
func FeatureID(serial int) ID { return ID{Feature: serial} }

// IsFeature reports whether id names a feature itself (FeatureID) rather than a ticket.
func (id ID) IsFeature() bool { return id.Number == 0 }

// Less orders IDs by feature, then number.
func (id ID) Less(o ID) bool {
	if id.Feature != o.Feature {
		return id.Feature < o.Feature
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
	return ID{Feature: f, Number: n}, nil
}

// parseRef parses a blocked_by entry: a ticket number in feature, or a full ID.
func parseRef(feature int, s string) (ID, error) {
	if localIDRe.MatchString(s) {
		n, _ := strconv.Atoi(s)
		return ID{Feature: feature, Number: n}, nil
	}
	return ParseID(s)
}

// Ticket is one parsed ticket file. Edits go through the setters, which keep the frontmatter's
// order, styles and comments; an unedited ticket marshals back to its original bytes.
type Ticket struct {
	ID          ID
	FeatureSlug string
	Slug        string
	Path        string

	Title     string
	Status    Status
	BlockedBy []ID
	Touches   []string
	Attempts  int
	Worker    string
	Branch    string
	Worktree  string
	PR        string

	// RaisedBy and RaisedBranch are set on a concern (a ticket of the concern inbox): the feature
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
	Attempts  int      `yaml:"attempts"`
	Worker    string   `yaml:"worker"`
	Branch    string   `yaml:"branch"`
	Worktree  string   `yaml:"worktree"`
	PR        string   `yaml:"pr"`

	RaisedBy     string `yaml:"raised_by"`
	RaisedBranch string `yaml:"raised_branch"`
}

// Parse parses ticket file data. id and the slugs come from the file's location (see Store).
func Parse(id ID, featureSlug, slug, path string, data []byte) (*Ticket, error) {
	fm, body, err := ParseFrontmatter(data)
	if err != nil {
		return nil, err
	}
	var f fields
	if err := fm.Decode(&f); err != nil {
		return nil, err
	}
	t := &Ticket{
		ID: id, FeatureSlug: featureSlug, Slug: slug, Path: path,
		Title: f.Title, Status: Status(f.Status), Touches: f.Touches, Attempts: f.Attempts,
		Worker: f.Worker, Branch: f.Branch, Worktree: f.Worktree, PR: f.PR,
		RaisedBy: f.RaisedBy, RaisedBranch: f.RaisedBranch,
		Body: body, fm: fm, raw: data,
	}
	if t.Title == "" {
		t.Title = slug
	}
	if !t.Status.Valid() {
		return nil, fmt.Errorf("frontmatter: status %q: want one of %v", f.Status, Statuses)
	}
	for _, ref := range f.BlockedBy {
		bid, err := parseRef(id.Feature, ref)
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

// SetAttempts sets the attempts field.
func (t *Ticket) SetAttempts(n int) {
	t.Attempts = n
	t.fm.SetInt("attempts", n)
	t.dirty = true
}

// SetWorker sets the worker field.
func (t *Ticket) SetWorker(s string) { t.Worker = s; t.setString("worker", s) }

// SetBranch sets the branch field.
func (t *Ticket) SetBranch(s string) { t.Branch = s; t.setString("branch", s) }

// SetWorktree sets the worktree field.
func (t *Ticket) SetWorktree(s string) { t.Worktree = s; t.setString("worktree", s) }

// SetPR sets the pr field.
func (t *Ticket) SetPR(s string) { t.PR = s; t.setString("pr", s) }

// SetBody replaces everything after the frontmatter.
func (t *Ticket) SetBody(b []byte) { t.Body = b; t.dirty = true }

func (t *Ticket) setString(key, value string) {
	t.fm.SetString(key, value)
	t.dirty = true
}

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
