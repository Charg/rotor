// Package reconcile is the loop that moves a project's tickets through the state machine.
//
// A pass observes the project (ticket files, event log, the core's terminals, git worktrees) into
// a State, asks the pure Plan for the actions that state calls for, and has an Effects carry them
// out. Plan has no side effects and reads nothing but its State, so it is table-tested; every
// effect lives behind Effects. A pass rebuilds its State from scratch, so it is idempotent and
// safe to run again after a restart.
package reconcile

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// MaxRedispatches is how many times a ticket's dead worker is replaced before the ticket fails.
// It counts redispatches since the ticket last went ready → in-progress, so a retried ticket starts
// over.
const MaxRedispatches = 1

// Kind is what an action does.
type Kind string

// Action kinds, in the order a pass plans them.
const (
	// Reap removes a done ticket's or feature's terminals, tabs, worktree and local branch.
	Reap Kind = "reap"
	// WatchReview takes a review ticket's or feature's next merge-policy step: open or poll its
	// PR, or say it waits for a local merge.
	WatchReview Kind = "watch-review"
	// Grade takes the next grading step on a grading ticket or feature: start graders, or act on
	// their verdicts.
	Grade Kind = "grade"
	// Redispatch replaces an in-progress ticket's dead worker on the same branch.
	Redispatch Kind = "redispatch"
	// Fail moves an in-progress ticket whose worker died too often to failed.
	Fail Kind = "fail"
	// Dispatch starts a worker on a ready ticket.
	Dispatch Kind = "dispatch"
)

// Action is one thing a pass will do to one ticket, or to a feature dispatched as a whole.
type Action struct {
	Kind Kind
	// ID is the ticket, or for a feature its ticket.FeatureID.
	ID ticket.ID
	// Reason says why, for the log and the board.
	Reason string
}

func (a Action) String() string {
	s := string(a.Kind) + " " + a.ID.String()
	if a.Reason != "" {
		s += " (" + a.Reason + ")"
	}
	return s
}

// Wait is a ticket the reconciler would act on but holds back, and why.
type Wait struct {
	ID     ticket.ID
	Reason string
}

func (w Wait) String() string { return w.ID.String() + " " + w.Reason }

// State is everything Plan looks at.
type State struct {
	Config config.Config
	// Tickets are the project's tickets, sorted by ID.
	Tickets []*ticket.Ticket
	// Features are the project's features, sorted by serial, with their tickets. A feature that is
	// not draft is dispatched as a whole and its tickets are not dispatched one by one; the tickets
	// of a draft feature, or of none, are.
	Features []*feature.Feature
	// Terminals are the project's core terminals, finished ones included.
	Terminals []hc.Terminal
	// CoreErr is set when the terminals couldn't be read. Every action depends on knowing which
	// workers are alive, so Plan then does nothing.
	CoreErr error
	// Worktrees are the repository's worktree paths.
	Worktrees []string
	// Redispatches counts each ticket's and feature's redispatches (see Redispatches).
	Redispatches map[ticket.ID]int
	// Graded are the tickets of grading features whose verdict this round is already collected.
	Graded map[ticket.ID]bool
	// Backoff holds tickets whose last action failed until the given time.
	Backoff map[ticket.ID]time.Time
	Now     time.Time
	// Grading and Reviewing say whether the grade and review hooks are installed; without one, Plan
	// doesn't plan its actions.
	Grading, Reviewing bool
}

// Decision is what Plan decided: the actions to take now, and the tickets it holds back.
type Decision struct {
	Actions []Action
	Waiting []Wait
}

// Plan returns the actions s calls for, in the order to take them.
func Plan(s State) []Action { return Decide(s).Actions }

// Decide is Plan, also reporting the tickets and features it holds back.
func Decide(s State) Decision {
	var d Decision
	if s.CoreErr != nil {
		return d
	}
	act := func(id ticket.ID, k Kind, reason string) {
		if until, ok := s.Backoff[id]; ok && s.Now.Before(until) {
			d.Waiting = append(d.Waiting, Wait{id, fmt.Sprintf("%s failed; retrying at %s", k, until.Format(time.TimeOnly))})
			return
		}
		d.Actions = append(d.Actions, Action{Kind: k, ID: id, Reason: reason})
	}

	// 1. Reap done tickets and features that still have something running or checked out.
	for _, t := range s.Tickets {
		if t.Status == ticket.Done {
			if left := s.leftovers(t); left != "" {
				act(t.ID, Reap, left)
			}
		}
	}
	for _, f := range s.features() {
		if f.Status == ticket.Done {
			if left := s.leftoversOf(featureUnit(s.Config, f)); left != "" {
				act(ticket.FeatureID(f.Serial), Reap, left)
			}
		}
	}
	// 2. Watch review tickets and features: their PRs, or (merge_policy local) the wait for a
	// person to accept them.
	if s.Reviewing {
		for _, t := range s.Tickets {
			if t.Status == ticket.Review {
				act(t.ID, WatchReview, "")
			}
		}
		for _, f := range s.features() {
			if f.Status == ticket.Review {
				act(ticket.FeatureID(f.Serial), WatchReview, "")
			}
		}
	}
	// 3. Take the next grading step for submitted tickets whose grader isn't busy, and for submitted
	// features unless every ticket's grader is busy or done with this round.
	if s.Grading {
		for _, t := range s.Tickets {
			if t.Status == ticket.Grading && !s.graderBusy(t) {
				act(t.ID, Grade, "")
			}
		}
		for _, f := range s.features() {
			if f.Status == ticket.Grading && !s.featureGradersBusy(f) {
				act(ticket.FeatureID(f.Serial), Grade, "")
			}
		}
	}
	// 4. Replace dead workers once, then fail the ticket or feature.
	for _, u := range s.units() {
		if u.status != ticket.InProgress {
			continue
		}
		dead := s.deadWorker(u)
		if dead == "" {
			continue
		}
		if n := s.Redispatches[u.id]; n < MaxRedispatches {
			act(u.id, Redispatch, dead)
		} else {
			act(u.id, Fail, fmt.Sprintf("%s after %d redispatch%s", dead, n, plural(n, "es")))
		}
	}
	// 5. Dispatch ready tickets and features, oldest first, up to max_workers, never two that touch
	// the same paths. Features and tickets dispatched one by one share the slots.
	var active []unit
	for _, u := range s.units() {
		if dispatch.Active(u.status) {
			active = append(active, u)
		}
	}
	for _, u := range s.candidates() {
		if left := s.leftoversOf(u); left != "" {
			d.Waiting = append(d.Waiting, Wait{u.id, "left over from an earlier worker: " + left + " (reap it)"})
			continue
		}
		if o := overlapping(u, active); o != nil {
			d.Waiting = append(d.Waiting, Wait{u.id, "touches overlap " + o.id.String()})
			continue
		}
		if len(active) >= s.Config.MaxWorkers {
			d.Waiting = append(d.Waiting, Wait{u.id, fmt.Sprintf("max_workers (%d) reached", s.Config.MaxWorkers)})
			continue
		}
		n := len(d.Actions)
		act(u.id, Dispatch, "")
		if len(d.Actions) > n {
			active = append(active, u)
		}
	}
	return d
}

// unit is what one worker works on: a ticket, or a whole feature (id is its ticket.FeatureID).
type unit struct {
	id        ticket.ID
	status    ticket.Status
	worker    string
	touches   []string
	worktrees []string // where its worktree is, planned or recorded
}

func ticketUnit(cfg config.Config, t *ticket.Ticket) unit {
	return unit{t.ID, t.Status, t.Worker, t.Touches, []string{dispatch.PlanFor(cfg, t).Worktree, t.Worktree}}
}

func featureUnit(cfg config.Config, f *feature.Feature) unit {
	return unit{ticket.FeatureID(f.Serial), f.Status, f.Worker, f.Touches(),
		[]string{dispatch.FeaturePlanFor(cfg, f).Worktree, f.Worktree}}
}

// features returns the features other than the inbox.
func (s State) features() []*feature.Feature {
	var out []*feature.Feature
	for _, f := range s.Features {
		if f.Kind != feature.KindInbox {
			out = append(out, f)
		}
	}
	return out
}

// units returns the tickets, then the features other than the inbox.
func (s State) units() []unit {
	var out []unit
	for _, t := range s.Tickets {
		out = append(out, ticketUnit(s.Config, t))
	}
	for _, f := range s.features() {
		out = append(out, featureUnit(s.Config, f))
	}
	return out
}

// candidates returns the ready tickets and features whose blockers are done, oldest feature first.
// A ticket of a feature that is not draft goes with its feature, never on its own; a concern in the
// inbox never goes.
func (s State) candidates() []unit {
	byID := map[ticket.ID]*ticket.Ticket{}
	for _, t := range s.Tickets {
		byID[t.ID] = t
	}
	bySerial := map[int]*feature.Feature{}
	for _, f := range s.Features {
		bySerial[f.Serial] = f
	}
	var out []unit
	for _, u := range s.units() {
		if u.status != ticket.Ready {
			continue
		}
		if u.id.IsFeature() {
			if !featureBlockersDone(bySerial[u.id.Feature], bySerial) {
				continue
			}
		} else if f := bySerial[u.id.Feature]; (f != nil && (f.Status != ticket.Draft || f.Kind == feature.KindInbox)) ||
			!blockersDone(byID[u.id], byID) {
			continue
		}
		out = append(out, u)
	}
	// Stable: tickets of one feature keep their order.
	slices.SortStableFunc(out, func(a, b unit) int { return a.id.Feature - b.id.Feature })
	return out
}

// blockersDone reports whether every ticket blocking t exists and is done.
func blockersDone(t *ticket.Ticket, byID map[ticket.ID]*ticket.Ticket) bool {
	for _, b := range t.BlockedBy {
		if bt := byID[b]; bt == nil || bt.Status != ticket.Done {
			return false
		}
	}
	return true
}

// featureBlockersDone reports whether every feature blocking f exists and is done.
func featureBlockersDone(f *feature.Feature, bySerial map[int]*feature.Feature) bool {
	for _, b := range f.BlockedBy {
		if bf := bySerial[b]; bf == nil || bf.Status != ticket.Done {
			return false
		}
	}
	return true
}

// overlapping returns the first active unit whose touches overlap u's, or nil. No touches declares
// no paths and overlaps nothing.
func overlapping(u unit, active []unit) *unit {
	for i, a := range active {
		for _, g := range u.touches {
			if slices.ContainsFunc(a.touches, func(h string) bool { return Overlap(g, h) }) {
				return &active[i]
			}
		}
	}
	return nil
}

// terminals returns u's terminals: those labelled with its ticket (or feature), plus the one at
// its recorded worker address. A ticket's terminals leave out its feature's graders, which also
// carry the ticket's label but belong to the feature.
func (s State) terminals(u unit) []hc.Terminal {
	key, label := u.id.String(), hc.LabelTicket
	if u.id.IsFeature() {
		label = hc.LabelFeature
	}
	var out []hc.Terminal
	for _, term := range s.Terminals {
		if !u.id.IsFeature() && term.Label(hc.LabelFeature) != "" {
			continue
		}
		if term.Label(label) == key || (u.worker != "" && term.Address == u.worker) {
			out = append(out, term)
		}
	}
	return out
}

func isGrader(term hc.Terminal) bool { return term.Label(hc.LabelRole) == hc.RoleGrader }

// worktree returns where u's worktree is, planned or recorded, if git has it.
func (s State) worktree(u unit) string {
	for _, p := range u.worktrees {
		if p != "" && slices.Contains(s.Worktrees, filepath.Clean(p)) {
			return p
		}
	}
	return ""
}

// leftovers describes what of ticket t is still around (terminals, worktree), or "".
func (s State) leftovers(t *ticket.Ticket) string { return s.leftoversOf(ticketUnit(s.Config, t)) }

// leftoversOf describes what of u is still around (terminals, worktree), or "".
func (s State) leftoversOf(u unit) string {
	var parts []string
	for _, term := range s.terminals(u) {
		parts = append(parts, "terminal "+term.Address)
	}
	if wt := s.worktree(u); wt != "" {
		parts = append(parts, "worktree")
	}
	return strings.Join(parts, ", ")
}

// graderBusy reports whether t has a grader still at it. An idle or exited grader leaves the next
// step to the grade hook, which tells a finished turn from a stale idle.
func (s State) graderBusy(t *ticket.Ticket) bool {
	return slices.ContainsFunc(s.terminals(ticketUnit(s.Config, t)), func(term hc.Terminal) bool {
		return isGrader(term) && grade.Busy(term)
	})
}

// featureGradersBusy reports whether a grading step on f has nothing to do yet: every ticket's
// grader is either still at it or already graded this round, and at least one is still at it.
func (s State) featureGradersBusy(f *feature.Feature) bool {
	terms := s.terminals(featureUnit(s.Config, f))
	busy := false
	for _, t := range f.Tickets {
		switch {
		case slices.ContainsFunc(terms, func(term hc.Terminal) bool {
			return isGrader(term) && term.Label(hc.LabelTicket) == t.ID.String() && grade.Busy(term)
		}):
			busy = true
		case !s.Graded[t.ID]:
			return false
		}
	}
	return busy
}

// deadWorker says how u's worker died, or "" if one is alive.
func (s State) deadWorker(u unit) string {
	var last *hc.Terminal
	for _, term := range s.terminals(u) {
		if isGrader(term) {
			continue
		}
		if term.Live() {
			return ""
		}
		if last == nil || term.Address == u.worker {
			last = &term
		}
	}
	switch {
	case last != nil:
		return "worker " + last.Address + " " + last.LiveState().String()
	case u.worker != "":
		return "worker " + u.worker + " is gone"
	default:
		return "no worker"
	}
}

// Redispatches counts each ticket's and feature's (under its ticket.FeatureID) redispatches in the
// event log since it last went ready → in-progress.
func Redispatches(evs []events.Event) map[ticket.ID]int {
	n := map[ticket.ID]int{}
	in := string(ticket.InProgress)
	for _, e := range evs {
		id, err := ticket.ParseID(e.Ticket)
		if err != nil {
			serial, ferr := feature.ParseSerial(e.Ticket)
			if ferr != nil {
				continue
			}
			id = ticket.FeatureID(serial)
		}
		switch {
		case e.From == string(ticket.Ready) && e.To == in:
			delete(n, id)
		case e.From == in && e.To == in && e.Actor == string(ticket.Rotor) &&
			strings.HasPrefix(e.Detail, dispatch.RedispatchDetail):
			n[id]++
		}
	}
	return n
}

func plural(n int, suffix string) string {
	if n == 1 {
		return ""
	}
	return suffix
}
