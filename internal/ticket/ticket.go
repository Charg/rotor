// Package ticket parses, edits and stores rotor tickets: markdown files with YAML frontmatter under
// .scratch/<feature>-<NNNNN>/issues/<NN>-<slug>.md.
package ticket

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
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

func (id ID) String() string { return fmt.Sprintf("%05d/%02d", id.Feature, id.Number) }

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

	// Body is everything after the closing frontmatter delimiter.
	Body []byte

	doc   *yaml.Node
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
}

const delim = "---"

// splitFrontmatter splits data into the frontmatter (without delimiters) and the body.
func splitFrontmatter(data []byte) (fm, body []byte, err error) {
	if !bytes.HasPrefix(data, []byte(delim+"\n")) {
		return nil, nil, errors.New("missing frontmatter: file must start with a --- line")
	}
	rest := data[len(delim)+1:]
	for i := 0; ; {
		j := bytes.IndexByte(rest[i:], '\n')
		line := rest[i:]
		if j >= 0 {
			line = rest[i : i+j]
		}
		if string(line) == delim {
			if j < 0 {
				return rest[:i], nil, nil
			}
			return rest[:i], rest[i+j+1:], nil
		}
		if j < 0 {
			return nil, nil, errors.New("unterminated frontmatter: no closing --- line")
		}
		i += j + 1
	}
}

// Parse parses ticket file data. id and the slugs come from the file's location (see Store).
func Parse(id ID, featureSlug, slug, path string, data []byte) (*Ticket, error) {
	fm, body, err := splitFrontmatter(data)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(fm, &doc); err != nil {
		return nil, fmt.Errorf("frontmatter: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("frontmatter: must be a YAML mapping")
	}
	var f fields
	if err := doc.Content[0].Decode(&f); err != nil {
		return nil, fmt.Errorf("frontmatter: %w", err)
	}
	t := &Ticket{
		ID: id, FeatureSlug: featureSlug, Slug: slug, Path: path,
		Title: f.Title, Status: Status(f.Status), Touches: f.Touches, Attempts: f.Attempts,
		Worker: f.Worker, Branch: f.Branch, Worktree: f.Worktree, PR: f.PR,
		Body: body, doc: &doc, raw: data,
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
	var buf bytes.Buffer
	buf.WriteString(delim + "\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(t.doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	buf.WriteString(delim + "\n")
	buf.Write(t.Body)
	return buf.Bytes(), nil
}

// SetStatus sets the status field.
func (t *Ticket) SetStatus(s Status) { t.Status = s; t.setScalar("status", "!!str", string(s), 0) }

// SetAttempts sets the attempts field.
func (t *Ticket) SetAttempts(n int) {
	t.Attempts = n
	t.setScalar("attempts", "!!int", strconv.Itoa(n), 0)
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
	t.setScalar(key, "!!str", value, yaml.DoubleQuotedStyle)
}

// setScalar replaces key's value node, keeping its comments and (for an existing scalar) its style.
// newStyle applies when the key is new or its value wasn't a scalar.
func (t *Ticket) setScalar(key, tag, value string, newStyle yaml.Style) {
	n := t.valueNode(key)
	style := newStyle
	if n.Kind == yaml.ScalarNode {
		style = n.Style
	}
	*n = yaml.Node{
		Kind: yaml.ScalarNode, Tag: tag, Value: value, Style: style,
		HeadComment: n.HeadComment, LineComment: n.LineComment, FootComment: n.FootComment,
	}
	t.dirty = true
}

// valueNode returns the value node for key, appending the key if it's missing.
func (t *Ticket) valueNode(key string) *yaml.Node {
	m := t.doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	v := &yaml.Node{}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

// AppendSection appends a "## heading" section holding text to the end of the body.
func (t *Ticket) AppendSection(heading, text string) {
	body := bytes.TrimRight(t.Body, "\n")
	var buf bytes.Buffer
	buf.Write(body)
	if len(body) > 0 {
		buf.WriteString("\n\n")
	}
	fmt.Fprintf(&buf, "## %s\n\n%s\n", heading, strings.TrimSpace(text))
	t.SetBody(buf.Bytes())
}
