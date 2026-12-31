package job

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/Charg/rotor/internal/ticket"
)

const (
	// KindFeature is the default kind: a spec with no kind, or kind: feature, is a job that is
	// readied, dispatched to a worker, graded and reviewed.
	KindFeature = "feature"
	// KindBug is a bug: reproduced with a failing test first, then fixed. Its tickets are optional,
	// its spec needs a "## Reproduction" section, and its default commit type is fix.
	KindBug = "bug"
	// KindChore is mechanical work with no behaviour change (a dependency bump, a rename, a lint
	// cleanup): its tickets are optional, its default commit type is chore, and no agent grades it:
	// rotor runs verify and checks touches (GradeVerify).
	KindChore = "chore"
	// KindSpike is a question to answer, not a change to make: its spec needs a "## Questions"
	// section and has no tickets, its worker writes a report (the result file) and its commits are
	// prototypes. It is graded as a whole and goes from grading straight to done: no merging, no PR.
	KindSpike = "spike"
	// KindInbox marks the concern inbox: a standing job that is never readied or dispatched.
	KindInbox = "inbox"
)

// Playbook is what differs by kind. Code outside this package asks a job's playbook (or Check)
// how it behaves instead of comparing kinds.
type Playbook struct {
	// Kind is the canonical kind name ("feature", never "").
	Kind string
	// Dispatched reports whether rotor plans for and dispatches jobs of this kind.
	Dispatched bool
	// Rules is the kind's state machine: every allowed transition. Anything not listed is rejected.
	// A kind with no rules never moves.
	Rules []ticket.Rule
	// DefaultType is the conventional-commit type of a spec of this kind without a type field.
	DefaultType string
	// Tickets says whether a job of this kind needs tickets to be readied. A ticketless
	// job's worker commits with the bare-serial trailer "Rotor-Ticket: <NNNNN>".
	Tickets TicketPolicy
	// NeedsTouches says a job of this kind with no tickets must declare touches in its spec
	// before it is readied: its changes are checked against them (a chore, GradeVerify).
	NeedsTouches bool
	// SpecSections are the "## " headings a spec of this kind must have before it is readied.
	SpecSections []string
	// PromptOverride reports whether [worker] prompt and [grader] prompt in rotor.toml replace this
	// kind's built-in prompts. Other kinds always use the built-in ones.
	PromptOverride bool
	// Grading is how a submitted job of this kind is graded.
	Grading Grading
	// Deliverable is what a satisfied grade hands over: a PR to review, or a report.
	Deliverable Deliverable
	// Reviewed says a satisfied job of this kind goes through code review (ticket.Review) before
	// merging, while [review] is enabled. A kind that delivers a report is never reviewed.
	Reviewed bool
}

// Deliverable is what a kind's jobs produce once graded.
type Deliverable int

const (
	// DeliverPR: a satisfied job moves to merging, where rotor opens and watches its PR.
	DeliverPR Deliverable = iota
	// DeliverReport: a satisfied job moves straight to done and its result is kept as the
	// report; nothing is merged and nothing goes through merging.
	DeliverReport
)

// Satisfied is the status a satisfied grade moves a job of this kind to: review for a reviewed
// kind while review (the [review] enabled setting) is on, else merging for a PR; done for a
// report.
func (p Playbook) Satisfied(review bool) ticket.Status {
	switch {
	case p.Deliverable == DeliverReport:
		return ticket.Done
	case p.Reviewed && review:
		return ticket.Review
	}
	return ticket.Merging
}

// Grading is how a kind's jobs are graded.
type Grading int

const (
	// GradePerTicket runs one grader per ticket, each judging its ticket's acceptance criteria.
	GradePerTicket Grading = iota
	// GradeWholeUnit runs one grader for the whole job, with the kind's own grader prompt.
	GradeWholeUnit
	// GradeVerify runs no agent: rotor runs the verify commands in the job's worktree and
	// checks its changes against touches.
	GradeVerify
)

// WholeUnit reports whether a kind's jobs are graded as one subject (ticket.JobID), by a
// whole-unit grader agent or by rotor running verify, rather than ticket by ticket.
func (g Grading) WholeUnit() bool { return g == GradeWholeUnit || g == GradeVerify }

// Agent reports whether grading starts an agent; GradeVerify runs a plain command instead.
func (g Grading) Agent() bool { return g != GradeVerify }

// TicketPolicy is whether a kind's jobs need tickets.
type TicketPolicy int

const (
	// TicketsRequired: a job with no tickets is not readied.
	TicketsRequired TicketPolicy = iota
	// TicketsOptional: a job may be readied with no tickets; its worker commits with the
	// bare-serial trailer and submits.
	TicketsOptional
	// TicketsNone: a job must have no tickets to be readied, and its worker submits with the
	// result file alone, without a trailer commit.
	TicketsNone
)

// playbooks are the registered kinds, in the order Kinds lists them.
var playbooks = []Playbook{
	{Kind: KindFeature, Dispatched: true, Rules: jobRules, DefaultType: DefaultType, Tickets: TicketsRequired,
		PromptOverride: true, Reviewed: true},
	{
		Kind: KindBug, Dispatched: true, Rules: jobRules, DefaultType: "fix", Tickets: TicketsOptional,
		SpecSections: []string{"Reproduction"}, Grading: GradeWholeUnit, Reviewed: true,
	},
	{
		Kind: KindChore, Dispatched: true, Rules: jobRules, DefaultType: "chore", Tickets: TicketsOptional,
		NeedsTouches: true, Grading: GradeVerify, Reviewed: true,
	},
	{
		Kind: KindSpike, Dispatched: true, Rules: spikeRules, Tickets: TicketsNone,
		SpecSections: []string{"Questions"}, Grading: GradeWholeUnit, Deliverable: DeliverReport,
	},
	{Kind: KindInbox, DefaultType: DefaultType},
}

// Kinds lists the valid values of kind; a spec with none is a feature.
var Kinds = func() []string {
	kinds := make([]string, len(playbooks))
	for i, p := range playbooks {
		kinds[i] = p.Kind
	}
	return kinds
}()

// DispatchedKinds lists the kinds rotor dispatches (Playbook.Dispatched), in Kinds' order: the
// kinds a job can be created as (New).
func DispatchedKinds() []string {
	var kinds []string
	for _, p := range playbooks {
		if p.Dispatched {
			kinds = append(kinds, p.Kind)
		}
	}
	return kinds
}

// jobRules is a job's state machine.
var jobRules = []ticket.Rule{
	// A person readies a job; so does a goal director, on the jobs it created (action.DirectorMay).
	{From: ticket.Draft, To: ticket.Ready, Actors: []ticket.Actor{ticket.Human, ticket.Director}},
	// A person (or the director, on its own jobs) parks a ready job rotor hasn't dispatched yet
	// (rotor job park, action.ParkJob).
	{From: ticket.Ready, To: ticket.Draft, Actors: []ticket.Actor{ticket.Human, ticket.Director}},
	{From: ticket.Ready, To: ticket.InProgress, Actors: []ticket.Actor{ticket.Rotor}},
	{From: ticket.InProgress, To: ticket.NeedsInput, Actors: []ticket.Actor{ticket.Worker}},
	{From: ticket.NeedsInput, To: ticket.InProgress, Actors: []ticket.Actor{ticket.Human}},
	{From: ticket.InProgress, To: ticket.Grading, Actors: []ticket.Actor{ticket.Worker}},
	{From: ticket.Grading, To: ticket.InProgress, Actors: []ticket.Actor{ticket.Rotor}},
	{From: ticket.Grading, To: ticket.Merging, Actors: []ticket.Actor{ticket.Rotor}},
	{From: ticket.Grading, To: ticket.Review, Actors: []ticket.Actor{ticket.Rotor}},
	// A person waives review (rotor job waive): review → merging, or failed → merging for a job
	// that failed at review (Transition checks the event log for that).
	{From: ticket.Review, To: ticket.Merging, Actors: []ticket.Actor{ticket.Human, ticket.Rotor}},
	{From: ticket.Review, To: ticket.InProgress, Actors: []ticket.Actor{ticket.Rotor}}, // changes requested
	{From: ticket.Merging, To: ticket.Done, Actors: []ticket.Actor{ticket.Rotor}},
	{From: ticket.Merging, To: ticket.InProgress, Actors: []ticket.Actor{ticket.Rotor}}, // the PR's required checks failed twice
	// Any queued or active job can be failed; failed jobs go back to ready.
	{From: ticket.Ready, To: ticket.Failed, Actors: []ticket.Actor{ticket.Human, ticket.Rotor}},
	{From: ticket.InProgress, To: ticket.Failed, Actors: []ticket.Actor{ticket.Human, ticket.Rotor}},
	{From: ticket.NeedsInput, To: ticket.Failed, Actors: []ticket.Actor{ticket.Human, ticket.Rotor}},
	{From: ticket.Grading, To: ticket.Failed, Actors: []ticket.Actor{ticket.Human, ticket.Rotor}},
	{From: ticket.Review, To: ticket.Failed, Actors: []ticket.Actor{ticket.Human, ticket.Rotor}},
	{From: ticket.Merging, To: ticket.Failed, Actors: []ticket.Actor{ticket.Human, ticket.Rotor}},
	// A retry; the director retries only jobs it created. It never fails a job or waives review.
	{From: ticket.Failed, To: ticket.Ready, Actors: []ticket.Actor{ticket.Human, ticket.Rotor, ticket.Director}},
	{From: ticket.Failed, To: ticket.Merging, Actors: []ticket.Actor{ticket.Human}},
	// A person (or the director, on its own jobs) parks a failed job rotor never dispatched
	// (rotor job park, action.ParkJob).
	{From: ticket.Failed, To: ticket.Draft, Actors: []ticket.Actor{ticket.Human, ticket.Director}},
	// A failed job's recorded PR was merged outside rotor, by hand ((*merge.Watcher).WatchFailed).
	{From: ticket.Failed, To: ticket.Done, Actors: []ticket.Actor{ticket.Rotor}},
	// A failed job replaced by others (rotor job supersede, action.SupersedeJob): final.
	{From: ticket.Failed, To: ticket.Superseded, Actors: []ticket.Actor{ticket.Human, ticket.Director}},
}

// spikeRules is a spike's state machine: a feature's without review and merging, nor failed → done
// (it has no PR to be merged), and with grading → done.
var spikeRules = func() []ticket.Rule {
	var rules []ticket.Rule
	for _, r := range jobRules {
		if r.From == ticket.Merging || r.To == ticket.Merging || r.From == ticket.Review || r.To == ticket.Review ||
			(r.From == ticket.Failed && r.To == ticket.Done) {
			continue
		}
		rules = append(rules, r)
		if r.From == ticket.Grading && r.To == ticket.InProgress {
			rules = append(rules, ticket.Rule{From: ticket.Grading, To: ticket.Done, Actors: []ticket.Actor{ticket.Rotor}})
		}
	}
	return rules
}()

// ErrNeverMoves is Check's refusal for a kind with no rules: the job is the concern inbox. Its
// text follows the job's ID: "job 00001 is the concern inbox: ...".
var ErrNeverMoves = errors.New("is the concern inbox: it is never readied, dispatched or failed")

// IsInbox reports whether f is the concern inbox. Use it where code needs the inbox itself (to file
// or list concerns); ask the playbook or Check for how a job behaves.
func IsInbox(f *Job) bool { return f.Playbook().Kind == KindInbox }

// PlaybookFor returns the playbook of a kind; "" is a feature. ok is false for an unknown kind.
func PlaybookFor(kind string) (Playbook, bool) {
	if kind == "" {
		kind = KindFeature
	}
	for _, p := range playbooks {
		if p.Kind == kind {
			return p, true
		}
	}
	return Playbook{}, false
}

// Playbook returns the job's playbook. Parse rejects unknown kinds, so a parsed job always
// has one; an unknown kind gets a playbook with no rules that is never dispatched.
func (f *Job) Playbook() Playbook {
	p, ok := PlaybookFor(f.Kind)
	if !ok {
		return Playbook{Kind: f.Kind}
	}
	return p
}

// RulesFor returns a kind's state machine; nil for a kind with none or an unknown kind.
func RulesFor(kind string) []ticket.Rule {
	p, _ := PlaybookFor(kind)
	return p.Rules
}

// MissingSections returns the playbook's SpecSections that the job's spec lacks as a
// "## <name>" heading, in playbook order.
func MissingSections(f *Job) []string {
	var missing []string
	for _, name := range f.Playbook().SpecSections {
		re := regexp.MustCompile(`(?m)^## +` + regexp.QuoteMeta(name) + `\s*$`)
		if !re.Match(f.Body) {
			missing = append(missing, name)
		}
	}
	return missing
}

// Check reports whether actor may move a job of the given kind from one status to another,
// following the kind's rules (RulesFor).
func Check(kind string, from, to ticket.Status, actor ticket.Actor) error {
	p, ok := PlaybookFor(kind)
	if !ok {
		return fmt.Errorf("unknown kind %q", kind)
	}
	if len(p.Rules) == 0 {
		return ErrNeverMoves
	}
	return ticket.CheckRules(p.Rules, from, to, actor)
}
