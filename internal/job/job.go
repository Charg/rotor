package job

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Charg/rotor/internal/ticket"
)

// SpecFile is the job's spec, relative to its directory.
const SpecFile = "spec.md"

// DefaultType is the conventional-commit type of a feature-kind spec without a type field; other
// kinds have their own (Playbook.DefaultType).
const DefaultType = "feat"

// Types lists the valid values of type: the conventional-commit types a job's PR title and
// merge commit can carry.
var Types = []string{"feat", "fix", "docs", "chore", "refactor", "ci", "test", "perf"}

var serialRe = regexp.MustCompile(`^\d{1,5}$`)

// ParseSerial parses a job serial such as "00003" or "3".
func ParseSerial(s string) (int, error) {
	if !serialRe.MatchString(s) {
		return 0, fmt.Errorf("invalid job serial %q: want <NNNNN>", s)
	}
	n, _ := strconv.Atoi(s)
	return n, nil
}

// FormatSerial formats a job serial as five digits.
func FormatSerial(n int) string { return fmt.Sprintf("%05d", n) }

// Job is one job directory: the state in its spec's frontmatter and its tickets. Edits go
// through the setters, which keep the frontmatter's order, styles and comments; the body is never
// touched.
type Job struct {
	Serial int
	Slug   string
	Dir    string
	Path   string // the spec

	Status    ticket.Status
	BlockedBy []int
	// MergesAfter are the jobs this one doesn't merge before: it is worked, graded, reviewed
	// and opened as a PR beside them, but its merging stage holds it until each is done.
	MergesAfter []int
	// Refs are the external tracker issues the job relates to and Closes those it finishes, each
	// a tracker key or an http(s) URL (TrackerRefs, CheckRefs, RefURL). They are only references:
	// rotor never calls a tracker.
	Refs     []string
	Closes   []string
	Attempts int
	Worker   string
	Branch   string
	Worktree string
	PR       string
	Kind     string
	// Type is the conventional-commit type of the job's PR title and merge commit: "" when the
	// spec has none, which means the playbook's DefaultType.
	Type string
	// Breaking marks the job's PR title and merge commit as a breaking change ("!").
	Breaking bool
	// SpecTouches are the touches globs in the spec's frontmatter. Only a job with no tickets
	// may set them (readying refuses both); Touches is what the job declares.
	SpecTouches []string
	// Repo names the project's repo the job works in (config.Config.ForRepo); "" is the primary
	// repo. Readying refuses a name the project has no repo of.
	Repo string
	// Goal is the slug of the goal (internal/goal) the job works toward, "" for an ad-hoc job.
	// Readying refuses a slug with no goal (CheckGoal).
	Goal string
	// CreatedBy says who wrote the job, e.g. "tick 14" for a goal director's tick; "" is a person
	// or the planner.
	CreatedBy string
	// SupersededBy are the jobs that replace a superseded job (rotor job supersede): its
	// dependents wait on them (Resolved).
	SupersededBy []int
	// Origin is the spike proposal (internal/proposal, "<NNNNN>/P<n>") the job came from, set only
	// when the proposal is closed into it; "" for any other job.
	Origin string

	// Derived is true when the spec has no frontmatter, so Status comes from the tickets.
	Derived bool
	// Body is the spec after the frontmatter, or all of it when there is none.
	Body []byte
	// Tickets are the job's tickets, sorted by number.
	Tickets []*ticket.Ticket

	fm    *ticket.Frontmatter
	raw   []byte
	dirty bool
}

type fields struct {
	Status      string   `yaml:"status"`
	BlockedBy   []string `yaml:"blocked_by"`
	MergesAfter []string `yaml:"merges_after"`
	Refs        []string `yaml:"refs"`
	Closes      []string `yaml:"closes"`
	Attempts    int      `yaml:"attempts"`
	Worker      string   `yaml:"worker"`
	Branch      string   `yaml:"branch"`
	Worktree    string   `yaml:"worktree"`
	PR          string   `yaml:"pr"`
	Kind        string   `yaml:"kind"`
	Type        string   `yaml:"type"`
	Breaking    bool     `yaml:"breaking"`
	Touches     []string `yaml:"touches"`
	Repo        string   `yaml:"repo"`
	Goal        string   `yaml:"goal"`
	CreatedBy   string   `yaml:"created_by"`
	Origin      string   `yaml:"origin"`
	// SupersededBy is superseded_by.
	SupersededBy []string `yaml:"superseded_by"`
}

// ID returns the job's serial as five digits.
func (f *Job) ID() string { return FormatSerial(f.Serial) }

// Title returns the spec's first "# " heading, or the slug.
func (f *Job) Title() string {
	if m := titleRe.FindSubmatch(f.Body); m != nil {
		return string(m[1])
	}
	return f.Slug
}

var titleRe = regexp.MustCompile(`(?m)^# +(.+?)\s*$`)

// CommitTitle is the job's PR title and merge commit subject, a conventional commit:
// "<type>(<slug>)[!]: <title>", where <type> is the spec's type or else the playbook's DefaultType,
// and <title> is the spec's heading without a leading
// "<slug>-<NNNNN> - ".
func CommitTitle(f *Job) string {
	typ := f.Type
	if typ == "" {
		typ = f.Playbook().DefaultType
	}
	if typ == "" {
		typ = DefaultType
	}
	bang := ""
	if f.Breaking {
		bang = "!"
	}
	title := strings.TrimPrefix(f.Title(), f.Slug+"-"+f.ID()+" - ")
	return fmt.Sprintf("%s(%s)%s: %s", typ, f.Slug, bang, title)
}

// DoneTickets counts the job's done tickets.
func (f *Job) DoneTickets() int {
	n := 0
	for _, t := range f.Tickets {
		if t.Status == ticket.Done {
			n++
		}
	}
	return n
}

// DeriveStatus is the status of a job with no frontmatter: done when it has tickets and every
// one is done, else draft.
func DeriveStatus(tickets []*ticket.Ticket) ticket.Status {
	if len(tickets) == 0 {
		return ticket.Draft
	}
	for _, t := range tickets {
		if t.Status != ticket.Done {
			return ticket.Draft
		}
	}
	return ticket.Done
}

// Parse parses spec data for the job serial/slug at dir. tickets are the job's tickets,
// used to derive the status of a spec with no frontmatter.
func Parse(serial int, slug, dir, path string, data []byte, tickets []*ticket.Ticket) (*Job, error) {
	f := &Job{Serial: serial, Slug: slug, Dir: dir, Path: path, Tickets: tickets, raw: data}
	if !ticket.HasFrontmatter(data) {
		f.Derived = true
		f.Body = data
		f.fm = ticket.NewFrontmatter()
		f.SetStatus(DeriveStatus(tickets))
		return f, nil
	}
	fm, body, err := ticket.ParseFrontmatter(data)
	if err != nil {
		return nil, err
	}
	var v fields
	if err := fm.Decode(&v); err != nil {
		return nil, err
	}
	f.fm, f.Body = fm, body
	f.Status, f.Attempts, f.Kind = ticket.Status(v.Status), v.Attempts, v.Kind
	f.Type, f.Breaking, f.SpecTouches, f.Repo = v.Type, v.Breaking, v.Touches, v.Repo
	f.Worker, f.Branch, f.Worktree, f.PR = v.Worker, v.Branch, v.Worktree, v.PR
	f.Refs, f.Closes = v.Refs, v.Closes
	f.Goal, f.CreatedBy, f.Origin = v.Goal, v.CreatedBy, v.Origin
	if v.Status == "" {
		// Frontmatter without a status: derive it, as for a spec with none.
		f.SetStatus(DeriveStatus(tickets))
		f.Derived = true
	}
	if !f.Status.Valid() {
		return nil, fmt.Errorf("frontmatter: status %q: want one of %v", v.Status, ticket.Statuses)
	}
	if _, ok := PlaybookFor(f.Kind); !ok {
		return nil, fmt.Errorf("frontmatter: kind %q: want one of %s, or none", f.Kind, strings.Join(Kinds, ", "))
	}
	if f.Type != "" && !slices.Contains(Types, f.Type) {
		return nil, fmt.Errorf("frontmatter: type %q: want one of %s", f.Type, strings.Join(Types, ", "))
	}
	for _, ref := range v.BlockedBy {
		n, err := ParseSerial(ref)
		if err != nil {
			return nil, fmt.Errorf("frontmatter: blocked_by: %w", err)
		}
		f.BlockedBy = append(f.BlockedBy, n)
	}
	for _, ref := range v.MergesAfter {
		n, err := ParseSerial(ref)
		if err != nil {
			return nil, fmt.Errorf("frontmatter: merges_after: %w", err)
		}
		f.MergesAfter = append(f.MergesAfter, n)
	}
	for _, ref := range v.SupersededBy {
		n, err := ParseSerial(ref)
		if err != nil {
			return nil, fmt.Errorf("frontmatter: superseded_by: %w", err)
		}
		f.SupersededBy = append(f.SupersededBy, n)
	}
	return f, nil
}

// Marshal returns the spec file's bytes. An unedited spec with frontmatter marshals to its
// original bytes; a derived one gains frontmatter, with the body unchanged.
func (f *Job) Marshal() ([]byte, error) {
	if !f.dirty {
		return f.raw, nil
	}
	return f.fm.Render(f.Body)
}

// SetStatus sets the status field.
func (f *Job) SetStatus(s ticket.Status) {
	f.Status = s
	f.fm.SetPlain("status", string(s))
	f.dirty = true
}

// SetBlockedBy sets the blocked_by field.
func (f *Job) SetBlockedBy(serials []int) {
	f.BlockedBy = serials
	refs := make([]string, len(serials))
	for i, n := range serials {
		refs[i] = FormatSerial(n)
	}
	f.fm.SetStrings("blocked_by", refs)
	f.dirty = true
}

// SetMergesAfter sets the merges_after field.
func (f *Job) SetMergesAfter(serials []int) {
	f.MergesAfter = serials
	refs := make([]string, len(serials))
	for i, n := range serials {
		refs[i] = FormatSerial(n)
	}
	f.fm.SetStrings("merges_after", refs)
	f.dirty = true
}

// SetSupersededBy sets the superseded_by field.
func (f *Job) SetSupersededBy(serials []int) {
	f.SupersededBy = serials
	refs := make([]string, len(serials))
	for i, n := range serials {
		refs[i] = FormatSerial(n)
	}
	f.fm.SetStrings("superseded_by", refs)
	f.dirty = true
}

// SetAttempts sets the attempts field.
func (f *Job) SetAttempts(n int) { f.Attempts = n; f.fm.SetInt("attempts", n); f.dirty = true }

// SetWorker sets the worker field.
func (f *Job) SetWorker(s string) { f.Worker = s; f.setString("worker", s) }

// SetBranch sets the branch field.
func (f *Job) SetBranch(s string) { f.Branch = s; f.setString("branch", s) }

// SetWorktree sets the worktree field.
func (f *Job) SetWorktree(s string) { f.Worktree = s; f.setString("worktree", s) }

// SetPR sets the pr field.
func (f *Job) SetPR(s string) { f.PR = s; f.setString("pr", s) }

// SetKind sets the kind field.
func (f *Job) SetKind(s string) { f.Kind = s; f.setString("kind", s) }

// SetRepo sets the repo field.
func (f *Job) SetRepo(s string) { f.Repo = s; f.setString("repo", s) }

// SetGoal sets the goal field.
func (f *Job) SetGoal(s string) { f.Goal = s; f.setString("goal", s) }

// SetCreatedBy sets the created_by field.
func (f *Job) SetCreatedBy(s string) { f.CreatedBy = s; f.setString("created_by", s) }

// SetOrigin sets the origin field: the proposal the job came from. Only closing a proposal
// into the job sets it (action.CloseProposal).
func (f *Job) SetOrigin(s string) { f.Origin = s; f.setString("origin", s) }

// SetType sets the type field.
func (f *Job) SetType(s string) { f.Type = s; f.fm.SetPlain("type", s); f.dirty = true }

// SetBreaking sets the breaking field.
func (f *Job) SetBreaking(b bool) {
	f.Breaking = b
	f.fm.SetBool("breaking", b)
	f.dirty = true
}

func (f *Job) setString(key, value string) {
	f.fm.SetString(key, value)
	f.dirty = true
}
