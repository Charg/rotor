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
	// Reap removes a done ticket's terminals, tabs, worktree and local branch.
	Reap Kind = "reap"
	// WatchReview takes a review ticket's next merge-policy step: open or poll its PR, or say it
	// waits for a local merge.
	WatchReview Kind = "watch-review"
	// Grade takes the next grading step on a grading ticket: start a grader, or act on its verdict.
	Grade Kind = "grade"
	// Redispatch replaces an in-progress ticket's dead worker on the same branch.
	Redispatch Kind = "redispatch"
	// Fail moves an in-progress ticket whose worker died too often to failed.
	Fail Kind = "fail"
	// Dispatch starts a worker on a ready ticket.
	Dispatch Kind = "dispatch"
)

// Action is one thing a pass will do to one ticket.
type Action struct {
	Kind Kind
	ID   ticket.ID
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
	// Terminals are the project's core terminals, finished ones included.
	Terminals []hc.Terminal
	// CoreErr is set when the terminals couldn't be read. Every action depends on knowing which
	// workers are alive, so Plan then does nothing.
	CoreErr error
	// Worktrees are the repository's worktree paths.
	Worktrees []string
	// Redispatches counts each ticket's redispatches (see Redispatches).
	Redispatches map[ticket.ID]int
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

// Decide is Plan, also reporting the tickets it holds back.
func Decide(s State) Decision {
	var d Decision
	if s.CoreErr != nil {
		return d
	}
	byID := map[ticket.ID]*ticket.Ticket{}
	for _, t := range s.Tickets {
		byID[t.ID] = t
	}
	act := func(t *ticket.Ticket, k Kind, reason string) {
		if until, ok := s.Backoff[t.ID]; ok && s.Now.Before(until) {
			d.Waiting = append(d.Waiting, Wait{t.ID, fmt.Sprintf("%s failed; retrying at %s", k, until.Format(time.TimeOnly))})
			return
		}
		d.Actions = append(d.Actions, Action{Kind: k, ID: t.ID, Reason: reason})
	}

	// 1. Reap done tickets that still have something running or checked out.
	for _, t := range s.Tickets {
		if t.Status == ticket.Done {
			if left := s.leftovers(t); left != "" {
				act(t, Reap, left)
			}
		}
	}
	// 2. Watch review tickets: their PRs, or (merge_policy local) the wait for a person to accept them.
	if s.Reviewing {
		for _, t := range s.Tickets {
			if t.Status == ticket.Review {
				act(t, WatchReview, "")
			}
		}
	}
	// 3. Take the next grading step for submitted tickets whose grader isn't busy.
	if s.Grading {
		for _, t := range s.Tickets {
			if t.Status == ticket.Grading && !s.graderBusy(t) {
				act(t, Grade, "")
			}
		}
	}
	// 4. Replace dead workers once, then fail the ticket.
	for _, t := range s.Tickets {
		if t.Status != ticket.InProgress {
			continue
		}
		dead := s.deadWorker(t)
		if dead == "" {
			continue
		}
		if n := s.Redispatches[t.ID]; n < MaxRedispatches {
			act(t, Redispatch, dead)
		} else {
			act(t, Fail, fmt.Sprintf("%s after %d redispatch%s", dead, n, plural(n, "es")))
		}
	}
	// 5. Dispatch ready tickets, oldest first, up to max_workers, never two that touch the same paths.
	var active []*ticket.Ticket
	for _, t := range s.Tickets {
		if dispatch.Active(t.Status) {
			active = append(active, t)
		}
	}
	for _, t := range s.Tickets {
		if t.Status != ticket.Ready || !blockersDone(t, byID) {
			continue
		}
		if left := s.leftovers(t); left != "" {
			d.Waiting = append(d.Waiting, Wait{t.ID, "left over from an earlier worker: " + left + " (reap it)"})
			continue
		}
		if o := overlapping(t, active); o != nil {
			d.Waiting = append(d.Waiting, Wait{t.ID, "touches overlap " + o.ID.String()})
			continue
		}
		if len(active) >= s.Config.MaxWorkers {
			d.Waiting = append(d.Waiting, Wait{t.ID, fmt.Sprintf("max_workers (%d) reached", s.Config.MaxWorkers)})
			continue
		}
		n := len(d.Actions)
		act(t, Dispatch, "")
		if len(d.Actions) > n {
			active = append(active, t)
		}
	}
	return d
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

// overlapping returns the first active ticket whose touches overlap t's, or nil. A ticket with no
// touches declares no paths and overlaps nothing.
func overlapping(t *ticket.Ticket, active []*ticket.Ticket) *ticket.Ticket {
	for _, a := range active {
		for _, g := range t.Touches {
			if slices.ContainsFunc(a.Touches, func(h string) bool { return Overlap(g, h) }) {
				return a
			}
		}
	}
	return nil
}

// terminals returns t's terminals: those labelled with its ticket, plus the one at t.Worker.
func (s State) terminals(t *ticket.Ticket) []hc.Terminal {
	id := t.ID.String()
	var out []hc.Terminal
	for _, term := range s.Terminals {
		if term.Label(hc.LabelTicket) == id || (t.Worker != "" && term.Address == t.Worker) {
			out = append(out, term)
		}
	}
	return out
}

func isGrader(term hc.Terminal) bool { return term.Label(hc.LabelRole) == hc.RoleGrader }

// worktree returns where t's worktree is, recorded or planned, if git has it.
func (s State) worktree(t *ticket.Ticket) string {
	paths := []string{dispatch.PlanFor(s.Config, t).Worktree}
	if t.Worktree != "" {
		paths = append(paths, t.Worktree)
	}
	for _, p := range paths {
		if slices.Contains(s.Worktrees, filepath.Clean(p)) {
			return p
		}
	}
	return ""
}

// leftovers describes what of t is still around (terminals, worktree), or "".
func (s State) leftovers(t *ticket.Ticket) string {
	var parts []string
	for _, term := range s.terminals(t) {
		parts = append(parts, "terminal "+term.Address)
	}
	if wt := s.worktree(t); wt != "" {
		parts = append(parts, "worktree")
	}
	return strings.Join(parts, ", ")
}

// graderBusy reports whether t has a grader still at it. An idle or exited grader leaves the next
// step to the grade hook, which tells a finished turn from a stale idle.
func (s State) graderBusy(t *ticket.Ticket) bool {
	return slices.ContainsFunc(s.terminals(t), func(term hc.Terminal) bool { return isGrader(term) && grade.Busy(term) })
}

// deadWorker says how t's worker died, or "" if one is alive.
func (s State) deadWorker(t *ticket.Ticket) string {
	var last *hc.Terminal
	for _, term := range s.terminals(t) {
		if isGrader(term) {
			continue
		}
		if term.Live() {
			return ""
		}
		if last == nil || term.Address == t.Worker {
			last = &term
		}
	}
	switch {
	case last != nil:
		return "worker " + last.Address + " " + last.LiveState().String()
	case t.Worker != "":
		return "worker " + t.Worker + " is gone"
	default:
		return "no worker"
	}
}

// Redispatches counts each ticket's redispatches in the event log since it last went ready →
// in-progress.
func Redispatches(evs []events.Event) map[ticket.ID]int {
	n := map[ticket.ID]int{}
	in := string(ticket.InProgress)
	for _, e := range evs {
		id, err := ticket.ParseID(e.Ticket)
		if err != nil {
			continue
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
