package job

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// NewRequest asks New for a job.
type NewRequest struct {
	// Kind is the job's kind ("" is a feature); the concern inbox can't be created this way.
	Kind string
	// Slug is the job directory's name before the serial: lowercase words joined by "-".
	Slug string
	// Title goes in the spec's heading; "" leaves a placeholder.
	Title string
	// Repo is the project's repo the job works in ("" the primary); the caller checks the name.
	Repo string
	// Goal and Tick are set when a goal director's tick creates the job: the spec gets
	// goal: <Goal> and created_by: tick <Tick>.
	Goal string
	Tick int
	// Actor is who creates it, for the event log.
	Actor ticket.Actor
	// Body, when set, is the spec's body after its heading in place of the kind's skeleton
	// sections, and Touches and BlockedBy its frontmatter's: a job drafted from a spike's proposal
	// (action.DraftProposal).
	Body      string
	Touches   []string
	BlockedBy []int
}

// CreatedDetail is the detail of the event New logs: "created (<kind>)".
const CreatedDetail = "created"

var slugRe = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

// CheckSlug refuses a job slug that isn't lowercase letters and digits in words joined by "-".
func CheckSlug(slug string) error {
	if !slugRe.MatchString(slug) {
		return fmt.Errorf("invalid job slug %q: want lowercase words joined by -, e.g. fix-login", slug)
	}
	return nil
}

// CreatedByTick is a job's created_by for a director's tick n: "tick <n>".
func CreatedByTick(n int) string { return "tick " + strconv.Itoa(n) }

// New creates a draft job (`rotor job new`): under the ticket lock it picks the next serial (one
// more than the highest job directory under data's jobs/, or 1), creates <slug>-<NNNNN>/ with a
// draft spec.md skeleton for the kind (Skeleton) and logs one event (from "" to draft). Taking the
// lock keeps two creators (the planner and a director's tick) from picking one serial. It returns
// the job as written.
func New(data string, req NewRequest) (*Job, events.Event, error) {
	p, ok := PlaybookFor(req.Kind)
	if !ok {
		return nil, events.Event{}, fmt.Errorf("unknown kind %q: want one of %s", req.Kind, strings.Join(DispatchedKinds(), ", "))
	}
	if !p.Dispatched {
		return nil, events.Event{}, fmt.Errorf("kind %s can't be created with rotor job new", p.Kind)
	}
	if err := CheckSlug(req.Slug); err != nil {
		return nil, events.Event{}, err
	}
	if req.Goal != "" {
		if err := goal.CheckSlug(req.Goal); err != nil {
			return nil, events.Event{}, err
		}
		if !goal.Exists(data, req.Goal) {
			return nil, events.Event{}, fmt.Errorf("goal %q doesn't exist (no %s)", req.Goal, goal.Path(data, req.Goal))
		}
		if req.Tick < 1 {
			return nil, events.Event{}, fmt.Errorf("goal %s: tick %d: want 1 or more", req.Goal, req.Tick)
		}
	}
	unlock, err := ticket.Lock(data)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	serial, err := NextSerial(data)
	if err != nil {
		return nil, events.Event{}, err
	}
	dir := filepath.Join(data, home.Jobs, req.Slug+"-"+FormatSerial(serial))
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, events.Event{}, err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, events.Event{}, err
	}
	createdBy := ""
	if req.Goal != "" {
		createdBy = CreatedByTick(req.Tick)
	}
	spec := Skeleton(p.Kind, req.Slug, serial, req.Title, req.Repo, req.Goal, createdBy)
	if req.Body != "" {
		spec = drafted(p.Kind, req, serial, createdBy)
	}
	if err := ticket.WriteAtomic(filepath.Join(dir, SpecFile), spec); err != nil {
		return nil, events.Event{}, errors.Join(err, os.RemoveAll(dir))
	}
	f, err := read(dir, req.Slug, serial, nil)
	if err != nil {
		return nil, events.Event{}, err
	}
	ev := events.Event{
		TS: time.Now().UTC(), Ticket: f.ID(), To: string(ticket.Draft), Actor: string(req.Actor),
		Detail: CreatedDetail + " (" + p.Kind + ")", Goal: req.Goal, Tick: req.Tick,
	}
	if err := events.Append(data, ev); err != nil {
		return f, ev, fmt.Errorf("job %s created but event not logged: %w", f.ID(), err)
	}
	return f, ev, nil
}

// NextSerial is one more than the highest job serial under data's jobs/, or 1. Pick a serial only
// under the ticket lock, and create its directory before releasing it (New).
func NextSerial(data string) (int, error) {
	entries, err := os.ReadDir(filepath.Join(data, home.Jobs))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	top := 0
	for _, e := range entries {
		if _, serial, ok := ticket.ParseJobDir(e.Name()); ok && e.IsDir() {
			top = max(top, serial)
		}
	}
	return top + 1, nil
}

// drafted is a new draft spec.md with req's body, touches and blocked_by: the frontmatter
// Skeleton writes, then the heading and req.Body.
func drafted(kind string, req NewRequest, serial int, createdBy string) []byte {
	var b strings.Builder
	b.WriteString("---\nstatus: draft\n")
	if kind != KindFeature {
		b.WriteString("kind: " + kind + "\n")
	}
	refs := make([]string, len(req.BlockedBy))
	for i, n := range req.BlockedBy {
		refs[i] = strconv.Quote(FormatSerial(n))
	}
	b.WriteString("blocked_by: [" + strings.Join(refs, ", ") + "]\n")
	if len(req.Touches) > 0 {
		globs := make([]string, len(req.Touches))
		for i, g := range req.Touches {
			globs[i] = strconv.Quote(g)
		}
		b.WriteString("touches: [" + strings.Join(globs, ", ") + "]\n")
	}
	if req.Repo != "" {
		fmt.Fprintf(&b, "repo: %q\n", req.Repo)
	}
	if req.Goal != "" {
		fmt.Fprintf(&b, "goal: %q\n", req.Goal)
	}
	if createdBy != "" {
		fmt.Fprintf(&b, "created_by: %q\n", createdBy)
	}
	title := req.Title
	if title == "" {
		title = "<one-line title>"
	}
	fmt.Fprintf(&b, "---\n\n# %s-%s - %s\n\n%s\n", req.Slug, FormatSerial(serial), title, strings.TrimSpace(req.Body))
	return []byte(b.String())
}

// Skeleton is a new draft spec.md for a job of kind (canonical, "feature" for a feature): its
// frontmatter, with repo, goal and created_by only when set, and the sections the planner's
// templates give the kind, with any the playbook requires (SpecSections).
func Skeleton(kind, slug string, serial int, title, repo, goalSlug, createdBy string) []byte {
	if title == "" {
		title = "<one-line title>"
	}
	var b strings.Builder
	b.WriteString("---\nstatus: draft\n")
	if kind != KindFeature {
		b.WriteString("kind: " + kind + "\n")
	}
	b.WriteString("blocked_by: []\n")
	if repo != "" {
		fmt.Fprintf(&b, "repo: %q\n", repo)
	}
	if goalSlug != "" {
		fmt.Fprintf(&b, "goal: %q\n", goalSlug)
	}
	if createdBy != "" {
		fmt.Fprintf(&b, "created_by: %q\n", createdBy)
	}
	fmt.Fprintf(&b, "---\n\n# %s-%s - %s\n\n## Problem\n\n", slug, FormatSerial(serial), title)
	switch kind {
	case KindBug:
		b.WriteString("## Reproduction\n\n1. <the steps, or the command, that make it happen>\n\n" +
			"- Expected: <what should happen>\n- Actual: <what happens instead>\n\n## Where to look\n\n")
	case KindChore:
		b.WriteString("## Solution\n\n## Where to look\n\n")
	case KindSpike:
		b.WriteString("## Questions\n\n1. <a question the worker can answer with evidence>\n\n")
	default:
		b.WriteString("## Solution\n\n")
	}
	b.WriteString("### Out of scope\n")
	return []byte(b.String())
}
