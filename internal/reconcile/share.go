package reconcile

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// GoalFacts is what Observe found of the project's goals, for the dispatch step: which goal each
// job belongs to, the weights of the goals that share max_workers, and the goals that are held.
// Without On, Decide shares nothing and behaves as without goals.
type GoalFacts struct {
	// On is set when some goal is active, held or confirm (goal.Status.Shared).
	On bool
	// Of is each job's goal (its spec's goal field) when that goal shares; a job missing here is
	// ad hoc (goal.AdHoc).
	Of map[ticket.ID]string
	// Weight is the weight of each goal that shares and of goal.AdHoc (goal.Weights).
	Weight map[string]int
	// Held are the held goals, with why (their hold reason): their jobs start no worker.
	Held map[string]string
	// Spend is each sharing goal's live spend (cost.GoalSpend, through the Reconciler's cache), and
	// SpendErr why a goal's couldn't be read; planGoals starts no tick for such a goal (WaitGoalFacts).
	Spend    map[string]cost.Spend
	SpendErr map[string]string
}

// goalFacts gathers GoalFacts from the project's goals and jobs; adhoc is config's adhoc_weight.
// A goal whose goal.md can't be read (goal.List's problems) counts as held, so its jobs start no
// worker until it is fixed: it might be a held goal.
func goalFacts(goals []*goal.Goal, problems []ticket.Problem, jobs []*job.Job, adhoc int) GoalFacts {
	weight := goal.Weights(goals, adhoc)
	held := map[string]string{}
	for _, gl := range goals {
		if gl.Status == goal.Held {
			held[gl.Slug] = string(gl.Hold)
		}
	}
	for _, p := range problems {
		slug := filepath.Base(filepath.Dir(p.Path))
		held[slug] = "goal.md unreadable: " + firstLine(p.Err.Error())
	}
	if weight == nil && len(problems) == 0 {
		return GoalFacts{}
	}
	if weight == nil {
		weight = map[string]int{goal.AdHoc: max(adhoc, 0)}
	}
	g := GoalFacts{On: true, Of: map[ticket.ID]string{}, Weight: weight, Held: held}
	for _, f := range jobs {
		if f.Goal == goal.AdHoc {
			continue
		}
		_, shared := weight[f.Goal]
		_, unreadable := held[f.Goal]
		if shared || unreadable {
			g.Of[ticket.JobID(f.Serial)] = f.Goal
		}
	}
	return g
}

// firstLine is s up to its first newline.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func (g GoalFacts) of(id ticket.ID) string { return g.Of[id] }

// held says why id's goal is held, and whether it is.
func (g GoalFacts) held(id ticket.ID) (goalSlug, why string, ok bool) {
	if !g.On {
		return "", "", false
	}
	goalSlug = g.of(id)
	why, ok = g.Held[goalSlug]
	return goalSlug, why, ok
}

// heldWait is the WaitGoal of a job of held goal slug, waiting to do what.
func heldWait(id ticket.ID, slug, why, what string) Wait {
	reason := goalName(slug) + " held"
	if why != "" {
		reason += ": " + why
	}
	if what != "" {
		reason += "; " + what
	}
	return Wait{ID: id, Kind: WaitGoal, Goal: slug, Reason: reason}
}

// sharer admits dispatches against the goals' shares during one Decide.
type sharer struct {
	max    int
	share  map[string]int
	active map[string]int // active jobs per goal, growing as the pass dispatches
	demand map[string]int // dispatchable ready jobs per goal, shrinking as they dispatch
	total  int
}

func newSharer(g GoalFacts, max int, active []unit, demand map[string]int) *sharer {
	s := &sharer{max: max, share: goal.Shares(max, g.Weight), active: map[string]int{}, demand: demand}
	for _, u := range active {
		s.active[g.of(u.id)]++
		s.total++
	}
	return s
}

// owed counts the free slots goals other than slug are owed: each goal under its share with
// ready jobs that could start is owed the smaller of the two.
func (s *sharer) owed(slug string) int {
	n := 0
	for name, share := range s.share {
		if name == slug {
			continue
		}
		n += max(0, min(share-s.active[name], s.demand[name]))
	}
	return n
}

// admit says whether a ready job of goal slug may take a slot now, and why not: a goal under its
// share takes one of its own; at or over it, it borrows an idle slot only when more slots are free
// than the other goals are owed. A borrowed slot is never taken back: it returns when the borrowing
// job stops being active, and the owner, owed it, gets it first.
func (s *sharer) admit(slug string) (bool, string) {
	if s.active[slug] < s.share[slug] {
		return true, ""
	}
	owed := s.owed(slug)
	if s.max-s.total > owed {
		return true, ""
	}
	return false, ShareReason(slug, s.share[slug], s.max, owed)
}

// ShareReason is a WaitShare's reason: "goal port at its share (2 of 4 workers); 1 free slot owed
// to other goals", or for a share of 0 "goal port has no share of its own (0 of 4 workers): it
// runs only on borrowed slots; ...".
func ShareReason(slug string, share, max, owed int) string {
	owes := fmt.Sprintf("%d free slot%s owed to other goals", owed, plural(owed, "s"))
	if share == 0 {
		return fmt.Sprintf("%s has no share of its own (0 of %d workers): it runs only on borrowed slots; %s",
			goalName(slug), max, owes)
	}
	its := "its"
	if slug == goal.AdHoc {
		its = "their"
	}
	return fmt.Sprintf("%s at %s share (%d of %d workers); %s", goalName(slug), its, share, max, owes)
}

// took records a dispatch of a job of goal slug.
func (s *sharer) took(slug string) {
	s.active[slug]++
	s.total++
	if s.demand[slug] > 0 {
		s.demand[slug]--
	}
}

// goalName names goal slug in a wait's reason: "goal <slug>", or "ad-hoc jobs".
func goalName(slug string) string {
	if slug == goal.AdHoc {
		return "ad-hoc jobs"
	}
	return "goal " + slug
}

// demand counts, per goal, the ready jobs this pass could start but for max_workers and shares:
// goal not held, no blocking leftover (leftoversHold, as the dispatch loop asks), no overlap with
// active, not backing off. A job that
// a dispatch earlier in the pass comes to overlap still counts until the next pass.
func (s State) demand(active []unit) map[string]int {
	out := map[string]int{}
	for _, u := range s.candidates() {
		if _, _, held := s.Goals.held(u.id); held {
			continue
		}
		if _, blocks := s.leftoversHold(u); blocks {
			continue
		}
		if until, ok := s.Backoff[u.id]; ok && s.Now.Before(until) {
			continue
		}
		if on, _, _ := overlapping(u, active); len(on) > 0 {
			continue
		}
		out[s.Goals.of(u.id)]++
	}
	return out
}
