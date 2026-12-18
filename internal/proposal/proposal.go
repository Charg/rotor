package proposal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Status is a kept proposal's state.
type Status string

const (
	// Open is a kept proposal no one has triaged yet.
	Open Status = "open"
	// Closed is a triaged proposal: its outcome says where it went.
	Closed Status = "closed"
)

// OutcomeHeading is the body section Close writes the outcome under.
const OutcomeHeading = "Outcome"

// ID names one proposal of one spike: <NNNNN>/P<n>.
type ID struct {
	Spike int
	N     int
}

// String is the ID as "<NNNNN>/P<n>".
func (id ID) String() string { return job.FormatSerial(id.Spike) + "/" + Ref(id.N) }

// Ref is a proposal's number as its spike's other proposals name it in after: "P<n>".
func Ref(n int) string { return "P" + strconv.Itoa(n) }

var (
	idRe   = regexp.MustCompile(`^(\d{1,5})/[Pp](\d+)$`)
	refRe  = regexp.MustCompile(`^[Pp](\d+)$`)
	fileRe = regexp.MustCompile(`^P(\d+)-([a-z0-9]+(?:-[a-z0-9]+)*)\.md$`)
)

// ParseID parses "<NNNNN>/P<n>".
func ParseID(s string) (ID, error) {
	m := idRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return ID{}, fmt.Errorf("invalid proposal ID %q: want <NNNNN>/P<n>", s)
	}
	spike, _ := strconv.Atoi(m[1])
	n, err := strconv.Atoi(m[2])
	if err != nil || n < 1 {
		return ID{}, fmt.Errorf("invalid proposal ID %q: want <NNNNN>/P<n>", s)
	}
	return ID{Spike: spike, N: n}, nil
}

// ParseRef parses "P<n>", a proposal of the same spike.
func ParseRef(s string) (int, error) {
	m := refRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, fmt.Errorf("invalid proposal %q: want P<n>", s)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return 0, fmt.Errorf("invalid proposal %q: want P<n>", s)
	}
	return n, nil
}

// Dir is the worker's proposals directory for job serial, $ROTOR_PROPOSALS:
// <data>/state/proposals/<NNNNN>/.
func Dir(data string, serial int) string {
	return filepath.Join(data, home.State, "proposals", job.FormatSerial(serial))
}

// KeptDir is where a done spike's proposals are kept: proposals/ in its job directory.
func KeptDir(f *job.Job) string { return filepath.Join(f.Dir, "proposals") }

// Proposal is one proposal file.
type Proposal struct {
	// Path is the file.
	Path string
	ID   ID
	// Slug is the file name's slug, after P<n>-.
	Slug    string
	Title   string
	Kind    string
	Touches []string
	// Repo is the project's repo the follow-up works in, "" for the primary.
	Repo string
	// After are the numbers of the spike's proposals this one comes after.
	After []int
	// Status is "" in a worker-written file, Open or Closed once kept.
	Status Status
	// Outcome is the note Close recorded, Jobs the jobs it named.
	Outcome string
	Jobs    []int
	// Body is the file after the frontmatter.
	Body []byte

	fm *ticket.Frontmatter
}

type fields struct {
	Title   string   `yaml:"title"`
	Kind    string   `yaml:"kind"`
	Touches []string `yaml:"touches"`
	Repo    string   `yaml:"repo"`
	After   []string `yaml:"after"`
	Status  string   `yaml:"status"`
	Outcome string   `yaml:"outcome"`
	Jobs    []string `yaml:"jobs"`
}

// KindName is p's kind as a job's playbook names it ("feature" for none); its kind field as
// written when no playbook has it.
func (p *Proposal) KindName() string {
	if pb, ok := job.PlaybookFor(p.Kind); ok {
		return pb.Kind
	}
	return p.Kind
}

// Open reports whether p is kept and not yet triaged.
func (p *Proposal) Open() bool { return p.Status == Open }

// Load reads the proposals in dir, sorted by number. A missing or empty dir has none. Any file
// that doesn't parse, or isn't named P<n>-<slug>.md, is an error (Check lists every problem).
func Load(dir string) ([]*Proposal, error) {
	ps, problems := load(dir)
	if len(problems) > 0 {
		return ps, errors.Join(problems...)
	}
	return ps, nil
}

// LoadKept reads done spike f's kept proposals (KeptDir).
func LoadKept(f *job.Job) ([]*Proposal, error) { return Load(KeptDir(f)) }

// OpenOf returns the open ones of ps.
func OpenOf(ps []*Proposal) []*Proposal {
	var out []*Proposal
	for _, p := range ps {
		if p.Open() {
			out = append(out, p)
		}
	}
	return out
}

// Find returns proposal n of ps, or nil.
func Find(ps []*Proposal, n int) *Proposal {
	for _, p := range ps {
		if p.ID.N == n {
			return p
		}
	}
	return nil
}

// load reads dir's proposals and every problem with them.
func load(dir string) ([]*Proposal, []error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []error{err}
	}
	spike := spikeOf(dir)
	var ps []*Proposal
	var problems []error
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, err := read(filepath.Join(dir, e.Name()), spike)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		ps = append(ps, p)
	}
	slices.SortStableFunc(ps, func(a, b *Proposal) int { return a.ID.N - b.ID.N })
	return ps, problems
}

// spikeOf is the serial of the spike whose proposals dir holds: its parent job directory's for a
// kept one (proposals/), its own name for the worker's (state/proposals/<NNNNN>/), else 0.
func spikeOf(dir string) int {
	dir = filepath.Clean(dir)
	if filepath.Base(dir) == "proposals" {
		if _, serial, ok := ticket.ParseJobDir(filepath.Base(filepath.Dir(dir))); ok {
			return serial
		}
	}
	if n, err := job.ParseSerial(filepath.Base(dir)); err == nil {
		return n
	}
	return 0
}

// Read reads one proposal file.
func Read(path string) (*Proposal, error) { return read(path, spikeOf(filepath.Dir(path))) }

func read(path string, spike int) (*Proposal, error) {
	name := filepath.Base(path)
	m := fileRe.FindStringSubmatch(name)
	if m == nil {
		return nil, fmt.Errorf("%s: not a proposal file name: want P<n>-<slug>.md, e.g. P1-split-the-parser.md", name)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return nil, fmt.Errorf("%s: proposal number must be 1 or more", name)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fm, body, err := ticket.ParseFrontmatter(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	var v fields
	if err := fm.Decode(&v); err != nil {
		return nil, fmt.Errorf("%s: frontmatter: %w", name, err)
	}
	p := &Proposal{
		Path: path, ID: ID{Spike: spike, N: n}, Slug: m[2], Title: strings.TrimSpace(v.Title), Kind: v.Kind,
		Touches: v.Touches, Repo: v.Repo, Status: Status(v.Status), Outcome: v.Outcome, Body: body, fm: fm,
	}
	switch p.Status {
	case "", Open, Closed:
	default:
		return nil, fmt.Errorf("%s: status %q: want %s or %s", name, v.Status, Open, Closed)
	}
	for _, a := range v.After {
		k, err := ParseRef(a)
		if err != nil {
			return nil, fmt.Errorf("%s: after: %w", name, err)
		}
		p.After = append(p.After, k)
	}
	for _, s := range v.Jobs {
		k, err := job.ParseSerial(s)
		if err != nil {
			return nil, fmt.Errorf("%s: jobs: %w", name, err)
		}
		p.Jobs = append(p.Jobs, k)
	}
	return p, nil
}

// Check checks the proposals a spike's worker wrote in dir before it submits: every file parses
// and is named P<n>-<slug>.md, numbers are unique, each has a title, its kind is one rotor
// dispatches (feature, bug, chore or spike; none is a feature), its repo is empty or one of repos,
// every after names a proposal in dir, and no proposal comes after itself through after. A missing
// or empty dir is valid: zero proposals. The error lists every problem, one per line.
func Check(dir string, repos []string) error {
	ps, problems := load(dir)
	seen := map[int]*Proposal{}
	for _, p := range ps {
		if q := seen[p.ID.N]; q != nil {
			problems = append(problems, fmt.Errorf("%s and %s: both are %s: give each proposal its own number",
				filepath.Base(q.Path), filepath.Base(p.Path), Ref(p.ID.N)))
			continue
		}
		seen[p.ID.N] = p
	}
	for _, p := range ps {
		name := filepath.Base(p.Path)
		if p.Title == "" {
			problems = append(problems, fmt.Errorf("%s: no title", name))
		}
		if pb, ok := job.PlaybookFor(p.Kind); !ok || !pb.Dispatched {
			problems = append(problems, fmt.Errorf("%s: kind %q: want one of %s", name, p.Kind,
				strings.Join(job.DispatchedKinds(), ", ")))
		}
		if p.Repo != "" && !slices.Contains(repos, p.Repo) {
			problems = append(problems, fmt.Errorf("%s: repo %q: the project has no such repo (want one of %s)",
				name, p.Repo, strings.Join(repos, ", ")))
		}
		for _, a := range p.After {
			if seen[a] == nil {
				problems = append(problems, fmt.Errorf("%s: after names %s, which is not a proposal of this spike", name, Ref(a)))
			}
		}
	}
	if cycle := findCycle(seen); len(cycle) > 0 {
		refs := make([]string, len(cycle))
		for i, n := range cycle {
			refs[i] = Ref(n)
		}
		problems = append(problems, fmt.Errorf("after has a cycle: %s", strings.Join(refs, " → ")))
	}
	return errors.Join(problems...)
}

// findCycle returns one cycle through after, as the numbers along it with the first repeated at
// the end, or nil.
func findCycle(byN map[int]*Proposal) []int {
	const (
		unseen = iota
		visiting
		finished
	)
	state := map[int]int{}
	var stack []int
	var visit func(n int) []int
	visit = func(n int) []int {
		state[n] = visiting
		stack = append(stack, n)
		for _, a := range byN[n].After {
			if byN[a] == nil {
				continue
			}
			switch state[a] {
			case visiting:
				i := slices.Index(stack, a)
				return append(slices.Clone(stack[i:]), a)
			case unseen:
				if c := visit(a); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[n] = finished
		return nil
	}
	ns := make([]int, 0, len(byN))
	for n := range byN {
		ns = append(ns, n)
	}
	slices.Sort(ns)
	for _, n := range ns {
		if state[n] == unseen {
			if c := visit(n); c != nil {
				return c
			}
		}
	}
	return nil
}

// Close closes the open proposal at path: status closed, outcome note, jobs the jobs it went
// into (none for "won't do"), and note under "## Outcome" in its body. It returns the proposal as
// written.
func Close(path, note string, jobs []int) (*Proposal, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, errors.New("empty note: say where the proposal went, e.g. \"won't do: <reason>\"")
	}
	p, err := Read(path)
	if err != nil {
		return nil, err
	}
	if p.Status != Open {
		return nil, fmt.Errorf("proposal %s is %s, not %s", p.ID, or(string(p.Status), "not kept"), Open)
	}
	p.Status, p.Outcome, p.Jobs = Closed, note, slices.Clone(jobs)
	p.fm.SetPlain("status", string(Closed))
	p.fm.SetString("outcome", note)
	refs := make([]string, len(jobs))
	for i, n := range jobs {
		refs[i] = job.FormatSerial(n)
	}
	p.fm.SetStrings("jobs", refs)
	p.Body = ticket.WithSection(withoutSection(p.Body, OutcomeHeading), OutcomeHeading, note)
	return p, p.write()
}

// Reopen opens the closed proposal at path again, clearing its outcome, jobs and "## Outcome"
// section. It returns the proposal as written.
func Reopen(path string) (*Proposal, error) {
	p, err := Read(path)
	if err != nil {
		return nil, err
	}
	if p.Status != Closed {
		return nil, fmt.Errorf("proposal %s is %s, not %s", p.ID, or(string(p.Status), "not kept"), Closed)
	}
	p.Status, p.Outcome, p.Jobs = Open, "", nil
	p.fm.SetPlain("status", string(Open))
	p.fm.Delete("outcome")
	p.fm.Delete("jobs")
	p.Body = withoutSection(p.Body, OutcomeHeading)
	return p, p.write()
}

func (p *Proposal) write() error {
	b, err := p.fm.Render(p.Body)
	if err != nil {
		return err
	}
	return ticket.WriteAtomic(p.Path, b)
}

// withoutSection returns body without its "## heading" sections, each up to the next "## " or
// "# " heading.
func withoutSection(body []byte, heading string) []byte {
	lines := strings.SplitAfter(string(body), "\n")
	var out strings.Builder
	skip := false
	for _, l := range lines {
		t := strings.TrimRight(l, "\n")
		switch {
		case strings.HasPrefix(t, "## "):
			skip = strings.TrimSpace(strings.TrimPrefix(t, "## ")) == heading
		case strings.HasPrefix(t, "# "):
			skip = false
		}
		if !skip {
			out.WriteString(l)
		}
	}
	s := strings.TrimRight(out.String(), "\n")
	if s != "" {
		s += "\n"
	}
	return []byte(s)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Keep copies the proposals in from (a spike worker's Dir) to to (its KeptDir), each with status
// open, replacing any proposals kept there before. With none in from it leaves no to directory.
// On an error the earlier ones stay. Grading calls it, beside job.KeepReport, within the move of a
// spike from grading to done.
func Keep(from, to string) error {
	ps, err := Load(from)
	if err != nil {
		return fmt.Errorf("keep the proposals: %w", err)
	}
	if len(ps) == 0 {
		if err := os.RemoveAll(to); err != nil {
			return fmt.Errorf("keep the proposals: %w", err)
		}
		return nil
	}
	parent := filepath.Dir(to)
	tmp, err := os.MkdirTemp(parent, ".proposals-*")
	if err != nil {
		return fmt.Errorf("keep the proposals: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, p := range ps {
		p.Status, p.Outcome, p.Jobs = Open, "", nil
		p.fm.SetPlain("status", string(Open))
		p.fm.Delete("outcome")
		p.fm.Delete("jobs")
		p.Path = filepath.Join(tmp, filepath.Base(p.Path))
		if err := p.write(); err != nil {
			return fmt.Errorf("keep the proposals: %w", err)
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return fmt.Errorf("keep the proposals: %w", err)
	}
	if err := os.RemoveAll(to); err != nil {
		return fmt.Errorf("keep the proposals: %w", err)
	}
	if err := os.Rename(tmp, to); err != nil {
		return fmt.Errorf("keep the proposals: %w", err)
	}
	return nil
}
