package reconcile

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ticket"
	"github.com/Charg/rotor/internal/touches"
)

// MaxRedispatches is how many times a job's dead worker is replaced before the job fails.
// It counts redispatches since the job last went ready → in-progress, so a retried job
// starts over.
const MaxRedispatches = 1

// Kind is what an action does.
type Kind string

// Action kinds, in the order a pass plans them.
const (
	// Reap removes a done job's terminals, tabs, worktree and local branch, or what an earlier
	// worker of a ready job left behind that can't hold work.
	Reap Kind = "reap"
	// WatchMerge takes a merging job's next merge-policy step: open or poll its PR, or say it
	// waits for a local merge.
	WatchMerge Kind = "watch-merge"
	// WatchFailed checks whether a failed job's recorded PR was merged outside rotor, which moves
	// the job to done. It starts no agent.
	WatchFailed Kind = "watch-failed"
	// Grade takes the next grading step on a grading job: start graders, or act on their
	// verdicts.
	Grade Kind = "grade"
	// Review takes the next code review step on a job in review: start reviewers or the judge,
	// collect their output, or act on the judge's report.
	Review Kind = "review"
	// Redispatch replaces an in-progress job's dead worker on the same branch.
	Redispatch Kind = "redispatch"
	// Replace replaces an in-progress job's worker whose session can't carry on after the account
	// hold (limit.State.Bricked), on the same branch and worktree, without counting a redispatch.
	// Its Replaces is the old worker's terminal; its Reason names it and its session.
	Replace Kind = "replace"
	// Fail moves an in-progress job whose worker died too often to failed.
	Fail Kind = "fail"
	// Dispatch starts a worker on a ready job.
	Dispatch Kind = "dispatch"
	// Collision logs, once per pair and head, that a merging job's diff now reaches the touches
	// of an active job released past it (CollisionDetail). Its ID is the merging job's.
	Collision Kind = "collision"
	// Ship starts a build of Action.SHA of Action.Repo in a ship terminal (internal/ship); Deliver
	// starts the delivery of its kept build. Neither starts an agent. ShipSkip records SHA as
	// shipped without a build (when), and ShipLost ends a build or delivery whose process went
	// without a result. Their ID is zero.
	Ship     Kind = "ship"
	Deliver  Kind = "deliver"
	ShipSkip Kind = "ship-skip"
	ShipLost Kind = "ship-lost"
	// Preview starts a build of a merging job's preview at Action.SHA, its branch head, in a
	// previewer terminal (internal/ship); PreviewDeliver starts the delivery of its built preview.
	// Neither starts an agent. PreviewSkip records the head as needing no preview ([preview] when),
	// and PreviewLost ends a preview build or delivery whose process went without a result. Their
	// ID is the job's.
	Preview        Kind = "preview"
	PreviewDeliver Kind = "preview-deliver"
	PreviewSkip    Kind = "preview-skip"
	PreviewLost    Kind = "preview-lost"
)

// previewKind reports whether k is a preview action's.
func (k Kind) previewKind() bool {
	switch k {
	case Preview, PreviewDeliver, PreviewSkip, PreviewLost:
		return true
	}
	return false
}

// Action is one thing a pass will do to one job.
type Action struct {
	Kind Kind
	// ID is the job's ticket.JobID.
	ID ticket.ID
	// Reason says why, for the log and the board.
	Reason string
	// Resume is set on a Dispatch of a retried job (State.Retries): it carries on on the job's
	// branch and worktree ((*dispatch.Dispatcher).ResumeJob) rather than cutting fresh ones.
	Resume bool
	// Replaces is the terminal of the bricked worker a Replace replaces (limit.Replaced).
	Replaces string
	// Goal is set on a goal director's action (Tick, CollectTick, Measure, GoalHold, GoalWarn), whose
	// ID is zero; Director is the action as director.PlanGoal planned it.
	Goal     string
	Director *director.Action
	// Repo and SHA are a ship action's (Ship, Deliver, ShipSkip, ShipLost), whose ID is zero. SHA is
	// also a preview action's (Preview, PreviewDeliver, PreviewSkip, PreviewLost).
	Repo string
	SHA  string
}

// mayStartAgent reports whether an action of kind k can start an agent, which a pause or the
// account hold holds back.
// A grading step starts graders only when a ticket has had none this round; Decide tells.
func (k Kind) mayStartAgent() bool {
	switch k {
	case Dispatch, Redispatch, Replace, Grade, Review, Tick:
		return true
	}
	return false
}

func (a Action) String() string {
	if a.Goal != "" {
		return a.Director.String()
	}
	if a.Repo != "" {
		s := string(a.Kind) + " " + a.Repo + " " + ship.Short(a.SHA)
		if a.Reason != "" {
			s += " (" + a.Reason + ")"
		}
		return s
	}
	s := string(a.Kind) + " " + a.ID.String()
	if a.Resume {
		s += " resume"
	}
	if a.SHA != "" {
		s += " " + ship.Short(a.SHA)
	}
	if a.Reason != "" {
		s += " (" + a.Reason + ")"
	}
	return s
}

// WaitKind is why the reconciler holds a job back.
type WaitKind string

// Wait kinds.
const (
	// WaitOverlap: the job's touches overlap an active job's (Wait.On, Wait.Paths).
	WaitOverlap WaitKind = "overlap"
	// WaitMaxWorkers: max_workers jobs are already active.
	WaitMaxWorkers WaitKind = "max-workers"
	// WaitLeftover: an earlier worker left something behind that a dispatch would trip over, and
	// some of it may hold work (see Leftovers.Unsafe); what can't is reaped instead.
	WaitLeftover WaitKind = "leftover"
	// WaitBackoff: the job's last action failed; it retries at Wait.Until.
	WaitBackoff WaitKind = "backoff"
	// WaitPaused: rotor is paused (internal/pause), and the action would start an agent.
	WaitPaused WaitKind = "paused"
	// WaitLimited: the account hold is up (internal/limit), and the action would start an agent.
	// Its reason says when the hold lifts.
	WaitLimited WaitKind = "limited"
	// WaitSlots: the project has [slots] and none is free for the job's worktree (SlotFacts).
	WaitSlots WaitKind = "slots"
	// WaitShare: the job's goal (Wait.Goal, "" for ad-hoc jobs) already runs its share of
	// max_workers (goal.Shares) and no idle slot is free to borrow without taking one another goal
	// is owed (ShareReason).
	WaitShare WaitKind = "share"
	// WaitGoal: the job's goal (Wait.Goal) is held: its ready job doesn't start and its in-progress
	// job's dead worker isn't replaced until the goal is active again. The reason names the hold.
	WaitGoal WaitKind = "goal"
)

// Wait is a job the reconciler would act on but holds back, and why.
type Wait struct {
	ID   ticket.ID `json:"id"`
	Kind WaitKind  `json:"kind"`
	// On are the active jobs it overlaps (WaitOverlap only).
	On []ticket.ID `json:"on,omitempty"`
	// Goal is the job's goal (WaitShare, WaitGoal; "" for ad-hoc jobs).
	Goal string `json:"goal,omitempty"`
	// Paths are the touches globs of ID that overlap them (WaitOverlap only).
	Paths []string `json:"paths,omitempty"`
	// Until is when it retries (WaitBackoff), or when the account hold lifts (WaitLimited; zero
	// for a hold only rotor resume clears).
	Until time.Time `json:"until,omitzero"`
	// Reason says why, for people. A leftover hold's names its first unsafe leftover and the fix
	// (Leftovers.HoldReason).
	Reason string `json:"reason"`
	// Left lists every leftover (Leftovers.Items) and Unsafe what of them may hold work
	// (Leftovers.Unsafe), WaitLeftover only.
	Left   []string `json:"left,omitempty"`
	Unsafe []string `json:"unsafe,omitempty"`
	// Since is when the reconciler first saw this wait. Decide leaves it zero; the record a pass
	// writes (Record) fills it in and keeps it across passes and restarts.
	Since time.Time `json:"since,omitzero"`
}

func (w Wait) String() string { return w.ID.String() + " " + w.Reason }

// same reports whether w and o are the same hold: the same job, kind and blockers.
func (w Wait) same(o Wait) bool {
	return w.ID == o.ID && w.Kind == o.Kind && w.Goal == o.Goal && slices.Equal(w.On, o.On)
}

// State is everything Plan looks at.
type State struct {
	Config config.Config
	// Jobs are the project's jobs, sorted by serial, with their tickets.
	Jobs []*job.Job
	// Terminals are the project's core terminals, finished ones included.
	Terminals []hc.Terminal
	// CoreErr is set when the terminals couldn't be read. Every action depends on knowing which
	// workers are alive, so Plan then does nothing.
	CoreErr error
	// Worktrees are the repository's worktree paths.
	Worktrees []string
	// Reviews are the review worktrees git has for each job (dispatch.ReviewWorktrees), by its
	// ticket.JobID.
	Reviews map[ticket.ID][]string
	// Git holds what git says about the branch of each job that has a worktree, by the
	// job's ticket.JobID.
	Git map[ticket.ID]GitFacts
	// Redispatches counts each job's redispatches (see Redispatches).
	Redispatches map[ticket.ID]int
	// Retries are the jobs whose last move into ready came from failed (see Retries): a
	// dispatch resumes them on their branch, and their own leftovers don't hold them.
	Retries map[ticket.ID]bool
	// Graded are the tickets of grading jobs whose verdict this round is already collected (the
	// job's own ticket.JobID for a whole-unit grade, grade.Subjects).
	Graded map[ticket.ID]bool
	// GraderStarted are the tickets (or whole-unit jobs) of grading jobs that have had a
	// grader this round.
	GraderStarted map[ticket.ID]bool
	// ReviewStarted are the jobs in review whose round has started every agent it needs so far
	// (each reviewer, and the judge once they are all done), so a review step starts none.
	ReviewStarted map[ticket.ID]bool
	// FailedChecks is when each failed job with a PR is next due a check of it
	// (merge.FailedCheckAt), zero for never checked; nil without the merge hook.
	FailedChecks map[ticket.ID]time.Time
	// Collided are the collisions the event log already has (Collided), by merging job, released
	// job and head.
	Collided map[string]bool
	// Paused is set while rotor is paused: Decide then starts no agent.
	Paused bool
	// Limit is the account hold (internal/limit): while it holds at Now, Decide starts no agent.
	Limit limit.State
	// Slots is what the project's [slots] have free for dispatches (zero without [slots]).
	Slots SlotFacts
	// Goals is what the project's goals say about dispatching: each job's goal, the goals' weights
	// and the held goals.
	Goals GoalFacts
	// Backoff holds jobs whose last action failed until the given time.
	Backoff map[ticket.ID]time.Time
	// Directors are the goal director facts of each goal a pass may act on (directorFacts), and
	// DirectorErr why a goal's couldn't be read. Directing says the Director hook is installed:
	// without it, Decide plans only goal holds and budget warnings. GoalBackoff holds a goal whose
	// last tick, collection or measure failed until the given time.
	Directors   []director.Facts
	DirectorErr map[string]string
	Directing   bool
	GoalBackoff map[string]time.Time
	Now         time.Time
	// Grading, Reviewing and Merging say whether the grade, review and merge hooks are installed;
	// without one, Plan doesn't plan its actions.
	Grading, Reviewing, Merging bool
	// Ships are the facts of each repo with [ship] on (nil without the Ship hook); ShipLane says a
	// build or delivery holds the project's lane, and ShipBackoff holds a repo whose last start
	// failed until the given time.
	Ships       []ship.Facts
	ShipLane    bool
	ShipBackoff map[string]time.Time
	// Previews are the preview facts of each merging job of a repo with [preview] on, and of each
	// job whose preview build or delivery is under way (nil without the Ship hook). ShipBackoff
	// holds a job whose last preview start failed under previewBackoffKey.
	Previews []ship.PreviewFacts
}

// Decision is what Plan decided: the actions to take now, the jobs it holds back, and the goals
// whose tick it holds back (Wait.Goal set, ID zero).
type Decision struct {
	Actions []Action
	Waiting []Wait
	Goals   []Wait
	// Wake is when the next failed-PR check not due yet comes due (WatchFailed, past its job's
	// backoff), zero with none: Run wakes a pass for it.
	Wake time.Time
}

// Plan returns the actions s calls for, in the order to take them.
func Plan(s State) []Action { return Decide(s).Actions }

// Decide is Plan, also reporting the jobs it holds back.
func Decide(s State) Decision {
	var d Decision
	if s.CoreErr != nil {
		return d
	}
	limited := s.Limit.Holds(s.Now)
	// hold holds back an action of kind k on id that would start what: paused, or limited.
	hold := func(id ticket.ID, k Kind, what string) bool {
		switch {
		case s.Paused:
			d.Waiting = append(d.Waiting, Wait{ID: id, Kind: WaitPaused, Reason: "paused: " + string(k) + " would start " + what})
		case limited:
			d.Waiting = append(d.Waiting, Wait{ID: id, Kind: WaitLimited, Until: s.Limit.Lifts,
				Reason: "limited: " + string(k) + " would start " + what + "; " + s.Limit.What() + ", " + s.Limit.Until()})
		default:
			return false
		}
		return true
	}
	// act plans an action of kind k on id, unless pause, the hold or a backoff holds it back; it
	// reports whether it planned it.
	act := func(id ticket.ID, k Kind, reason string) bool {
		if (k == Dispatch || k == Redispatch || k == Replace) && hold(id, k, "a worker") {
			return false
		}
		if until, ok := s.Backoff[id]; ok && s.Now.Before(until) {
			d.Waiting = append(d.Waiting, Wait{ID: id, Kind: WaitBackoff, Until: until,
				Reason: fmt.Sprintf("%s failed; retrying at %s", k, until.Format(time.TimeOnly))})
			return false
		}
		d.Actions = append(d.Actions, Action{Kind: k, ID: id, Reason: reason})
		return true
	}

	// 1. Reap done and superseded jobs that still have something running or checked out (a
	// superseded job's branch is backed up, as for any job not done).
	for _, f := range s.jobs() {
		if f.Status == ticket.Done || f.Status == ticket.Superseded {
			if left := s.leftovers(jobUnit(s.Config, f)); left.Blocks() {
				act(ticket.JobID(f.Serial), Reap, left.String())
			}
		}
	}
	// 2. Watch merging jobs: their PRs, or (merge_policy local) the wait for a person to accept
	// them, or under local_accept auto their landing.
	if s.Merging {
		for _, f := range s.jobs() {
			if f.Status == ticket.Merging {
				act(ticket.JobID(f.Serial), WatchMerge, "")
			}
		}
	}
	// 2a. Check failed jobs' PRs for one merged outside rotor, each when its check is due. It starts
	// no agent, so neither pause nor the account hold holds it.
	if s.Merging {
		for _, f := range s.jobs() {
			id := ticket.JobID(f.Serial)
			at, ok := s.FailedChecks[id]
			if !ok || f.Status != ticket.Failed {
				continue
			}
			if !s.Now.Before(at) && act(id, WatchFailed, "") {
				continue
			}
			if until := s.Backoff[id]; until.After(at) {
				at = until
			}
			if d.Wake.IsZero() || at.Before(d.Wake) {
				d.Wake = at
			}
		}
	}
	// 2b. Log when a merging job's diff reaches the touches of an active job released past it,
	// once per pair and head. It changes no job, so neither pause nor backoff holds it.
	d.Actions = append(d.Actions, s.collisions()...)
	// 2c. Ship: builds and deliveries of the repos with [ship] on, one at a time (planShips). They
	// start no agent, so neither pause nor the account hold holds them.
	// Previews of merging jobs share the lane, after ship (planPreviews).
	ships, busy := s.planShips()
	d.Actions = append(d.Actions, ships...)
	d.Actions = append(d.Actions, s.planPreviews(busy)...)
	// 3. Take the next grading step for submitted jobs unless every ticket's grader is busy or
	// done with this round.
	if s.Grading {
		for _, f := range s.jobs() {
			if f.Status != ticket.Grading || s.gradersBusy(f) {
				continue
			}
			// A verify-only grade starts no agent, so neither pause nor the hold holds it back.
			id := ticket.JobID(f.Serial)
			if f.Playbook().Grading.Agent() && !s.gradersStarted(f) && hold(id, Grade, "a grader") {
				continue
			}
			act(id, Grade, "")
		}
	}
	// 3b. Take the next code review step for jobs in review unless every reviewer (or the judge)
	// they have running is busy.
	if s.Reviewing {
		for _, f := range s.jobs() {
			if f.Status != ticket.Review || s.reviewersBusy(f) {
				continue
			}
			id := ticket.JobID(f.Serial)
			if !s.ReviewStarted[id] && hold(id, Review, "a reviewer or the judge") {
				continue
			}
			act(id, Review, "")
		}
	}
	// 3c. Goal directors: collect ended ticks, then for each active goal its stop triggers, a
	// measure after a merge, and a tick once its triggers settled (director.PlanGoal). A hold planned
	// here keeps the goal's ready jobs back from the next pass on.
	s.planGoals(&d, limited)
	// 4. Replace dead workers once, then fail the job.
	for _, u := range s.units() {
		if u.status != ticket.InProgress {
			continue
		}
		dead := s.deadWorker(u)
		// A held goal's job starts no worker: its replacement waits until the goal is active again.
		slug, why, goalHeld := s.Goals.held(u.id)
		if dead == "" {
			// 4a. A worker whose session a usage limit bricked is replaced, not counted.
			b, ok := s.brickedWorker(u)
			switch {
			case !ok:
			case goalHeld:
				d.Waiting = append(d.Waiting, heldWait(u.id, slug, why, "worker "+b.Terminal+" bricked by the usage limit"))
			case act(u.id, Replace, "bricked by the usage limit: worker "+b.Terminal+" (session "+b.Session+")"):
				d.Actions[len(d.Actions)-1].Replaces = b.Terminal
			}
			continue
		}
		if n := s.Redispatches[u.id]; n < MaxRedispatches && goalHeld {
			d.Waiting = append(d.Waiting, heldWait(u.id, slug, why, dead))
		} else if n < MaxRedispatches {
			act(u.id, Redispatch, dead)
		} else {
			act(u.id, Fail, fmt.Sprintf("%s after %d redispatch%s", dead, n, plural(n, "es")))
		}
	}
	// 5. Dispatch ready jobs, oldest first, up to max_workers, never two that touch the same
	// paths. A merging job in a repo with diff_holds holds by its branch's real diff. With goals,
	// a held goal's jobs wait and each goal keeps to its share of max_workers (share.go).
	active := s.active()
	freeSlots := s.Slots.Free
	var shares *sharer
	if s.Goals.On {
		shares = newSharer(s.Goals, s.Config.MaxWorkers, active, s.demand(active))
	}
	for _, u := range s.candidates() {
		if slug, why, held := s.Goals.held(u.id); held {
			d.Waiting = append(d.Waiting, heldWait(u.id, slug, why, ""))
			continue
		}
		// A retried job resumes on its branch: its own leftovers (terminals, worktree, review
		// worktrees, commits) are what it carries on with. With its branch gone it starts over,
		// so its leftovers count as anyone's.
		retry := s.Retries[u.id]
		// What can't hold work is reaped, and the job dispatched on a later pass; the rest
		// waits for a person.
		if left, blocks := s.leftoversHold(u); blocks {
			if unsafe := left.Unsafe(); len(unsafe) > 0 {
				d.Waiting = append(d.Waiting, Wait{ID: u.id, Kind: WaitLeftover, Reason: left.HoldReason(),
					Left: left.Items(), Unsafe: unsafe})
			} else {
				act(u.id, Reap, "safe leftover: "+left.String())
			}
			continue
		}
		on, paths, released := overlapping(u, active)
		if len(on) > 0 {
			ids := make([]string, len(on))
			for i, o := range on {
				ids[i] = o.String()
			}
			d.Waiting = append(d.Waiting, Wait{ID: u.id, Kind: WaitOverlap, On: on, Paths: paths,
				Reason: "touches overlap " + strings.Join(ids, ", ")})
			continue
		}
		if len(active) >= s.Config.MaxWorkers {
			d.Waiting = append(d.Waiting, Wait{ID: u.id, Kind: WaitMaxWorkers,
				Reason: fmt.Sprintf("max_workers (%d) reached", s.Config.MaxWorkers)})
			continue
		}
		goalSlug := s.Goals.of(u.id)
		if shares != nil {
			if ok, why := shares.admit(goalSlug); !ok {
				d.Waiting = append(d.Waiting, Wait{ID: u.id, Kind: WaitShare, Goal: goalSlug, Reason: why})
				continue
			}
		}
		needSlot := s.Slots.On && !s.Slots.Held[u.id]
		// A job that will be reviewed leaves a slot free beside its own: job worktrees keep theirs
		// until reap, so jobs holding every slot would leave review waiting for one for good.
		keep := 0
		if u.reviewed {
			keep = 1
		}
		if needSlot && freeSlots <= keep {
			reason := fmt.Sprintf("no free slot in %s", s.Slots.Range)
			if freeSlots > 0 {
				reason = fmt.Sprintf("the last free slot in %s is kept for code review", s.Slots.Range)
			}
			d.Waiting = append(d.Waiting, Wait{ID: u.id, Kind: WaitSlots, Reason: reason})
			continue
		}
		n := len(d.Actions)
		act(u.id, Dispatch, releasedDetail(released))
		if len(d.Actions) > n {
			d.Actions[n].Resume = retry
			active = append(active, u)
			if shares != nil {
				shares.took(goalSlug)
			}
			if needSlot {
				freeSlots--
			}
		}
	}
	return d
}

// SlotFacts is what Observe found of the project's [slots] (internal/slot): the records and the
// busy probe, gathered there so the plan stays pure.
type SlotFacts struct {
	// On is set when the project has [slots]; without it the rest is zero and nothing waits.
	On bool
	// Range is the slots' range, "min..max", for the wait's reason.
	Range string
	// Free counts the slots neither claimed nor busy, counted up to the jobs that could need one
	// and one more (a reviewed job's dispatch leaves one free for code review).
	Free int
	// Held are the jobs whose own worktree already holds a slot: a dispatch of one (a resume)
	// needs no new one.
	Held map[ticket.ID]bool
}

// unit is what one worker works on: a whole job (id is its ticket.JobID).
type unit struct {
	id        ticket.ID
	status    ticket.Status
	worker    string
	touches   []string
	worktrees []string // where its worktree is, planned or recorded
	// repo is the name of the project's repo the job works in: touches overlap only within one.
	repo string
	// shared is its repo's shared_touches: the overlap check ignores touches entries they cover.
	shared []string
	// diffHolds is its repo's diff_holds.
	diffHolds bool
	// reviewed says a satisfied job goes through code review in its repo: its review worktrees
	// need slots beside its own (SlotFacts).
	reviewed bool
	// changed are the files its branch really changed (GitFacts.Changed), when diffed is set: an
	// active unit that holds others by its diff (State.diff).
	changed []string
	diffed  bool
}

// jobUnit is job f as a unit, its worktree planned in its repo. A job whose repo the project
// lacks (readying refuses one) is planned in cfg's.
func jobUnit(cfg config.Config, f *job.Job) unit {
	rc := repoConfig(cfg, f)
	return unit{id: ticket.JobID(f.Serial), status: f.Status, worker: f.Worker, touches: f.Touches(),
		worktrees: []string{dispatch.JobPlanFor(rc, f).Worktree, f.Worktree}, repo: rc.Repo, shared: rc.SharedTouches,
		diffHolds: rc.DiffHolds, reviewed: f.Playbook().Satisfied(rc.Review.Enabled) == ticket.Review}
}

// diff returns the files u's branch really changed, and true, when u holds others by them: it is
// in merging, its repo has diff_holds on and git told its diff (GitFacts.Diffed). Otherwise u holds
// by its declared touches.
func (s State) diff(u unit) ([]string, bool) {
	g := s.Git[u.id]
	if u.status != ticket.Merging || !u.diffHolds || !g.Diffed {
		return nil, false
	}
	return g.Changed, true
}

// active returns the active units (dispatch.Active), each with its diff when it holds by one
// (State.diff).
func (s State) active() []unit {
	var out []unit
	for _, u := range s.units() {
		if dispatch.Active(u.status) {
			u.changed, u.diffed = s.diff(u)
			out = append(out, u)
		}
	}
	return out
}

// releasedDetail is a dispatch's detail when it went ahead past merging jobs whose declared
// touches overlap its own but whose diff misses them; "" when there are none.
func releasedDetail(released []ticket.ID) string {
	if len(released) == 0 {
		return ""
	}
	ids := make([]string, len(released))
	for i, id := range released {
		ids[i] = id.String()
	}
	return "released past " + strings.Join(ids, ", ") + ": its diff misses our touches"
}

// jobs returns the jobs rotor dispatches: those whose playbook is Dispatched.
func (s State) jobs() []*job.Job {
	var out []*job.Job
	for _, f := range s.Jobs {
		if f.Playbook().Dispatched {
			out = append(out, f)
		}
	}
	return out
}

// units returns the jobs other than the inbox, as units.
func (s State) units() []unit {
	var out []unit
	for _, f := range s.jobs() {
		out = append(out, jobUnit(s.Config, f))
	}
	return out
}

// candidates returns the ready jobs whose blocking jobs are done, oldest first.
func (s State) candidates() []unit {
	bySerial := map[int]*job.Job{}
	for _, f := range s.Jobs {
		bySerial[f.Serial] = f
	}
	var out []unit
	for _, u := range s.units() {
		if u.status == ticket.Ready && jobBlockersDone(bySerial[u.id.Job], bySerial) {
			out = append(out, u)
		}
	}
	return out
}

// jobBlockersDone reports whether every job blocking f exists and is done, a superseded one
// counting as its replacements (job.Resolved).
func jobBlockersDone(f *job.Job, bySerial map[int]*job.Job) bool {
	get := func(n int) *job.Job { return bySerial[n] }
	for _, b := range f.BlockedBy {
		if !job.Resolved(b, get) {
			return false
		}
	}
	return true
}

// overlapping returns the active units in u's repo whose touches overlap u's, in order, and u's
// globs that overlap any of them. No touches declares no paths and overlaps nothing; units in
// different repos never overlap. Entries a unit's repo's shared_touches cover (touches.Covered)
// are left out on both sides, so paths never names one.
//
// An active unit that holds by its diff (unit.diffed, State.diff) overlaps u only when a file it
// changed matches one of u's globs (touches.Match), a file its shared_touches cover left out;
// released are those whose declared touches overlap u's but whose diff misses them.
func overlapping(u unit, active []unit) (on []ticket.ID, paths []string, released []ticket.ID) {
	mine := u.claimed()
	for _, a := range active {
		if a.repo != u.repo {
			continue
		}
		hits := func(g string) bool {
			return slices.ContainsFunc(a.claimed(), func(h string) bool { return touches.Overlap(g, h) })
		}
		declared := len(job.Overlap(u.touches, a.touches, u.shared)) > 0
		if a.diffed {
			files := a.claimedFiles()
			hits = func(g string) bool {
				return slices.ContainsFunc(files, func(f string) bool { return touches.Match(g, f) })
			}
		}
		hit := false
		for _, g := range mine {
			if hits(g) {
				hit = true
				if !slices.Contains(paths, g) {
					paths = append(paths, g)
				}
			}
		}
		switch {
		case hit && !slices.Contains(on, a.id):
			on = append(on, a.id)
		case !hit && declared:
			released = append(released, a.id)
		}
	}
	// Keep paths in u's declared order.
	slices.SortStableFunc(paths, func(a, b string) int {
		return slices.Index(u.touches, a) - slices.Index(u.touches, b)
	})
	return on, paths, released
}

// claimedFiles returns the files u's branch changed (unit.changed) that hold other jobs back: those
// its repo's shared_touches don't cover.
func (u unit) claimedFiles() []string {
	var out []string
	for _, f := range u.changed {
		if !touches.Covered(f, u.shared) {
			out = append(out, f)
		}
	}
	return out
}

// claimed returns u's touches that hold other jobs back: those its repo's shared_touches don't
// cover.
func (u unit) claimed() []string { return job.Claimed(u.touches, u.shared) }

// terminals returns u's terminals: those labelled with its job (its worker and its tickets'
// graders), plus the one at its recorded worker address. A shaping session is never one of them:
// it is a person's, not rotor's work on the job.
func (s State) terminals(u unit) []hc.Terminal {
	key := u.id.String()
	var out []hc.Terminal
	for _, term := range s.Terminals {
		if term.Shapes() {
			continue
		}
		if term.Job() == key || (u.worker != "" && term.Address == u.worker) {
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

// collisions are the Collision actions s calls for: for each merging unit that holds by its diff
// (State.diff), each other active unit of its repo whose declared touches overlap its own (one a
// diff_holds release let start) and whose claimed touches a file of the diff now matches, unless
// the event log already has it at this head (State.Collided).
func (s State) collisions() []Action {
	active := s.active()
	var out []Action
	for _, m := range active {
		if !m.diffed {
			continue
		}
		head := s.Git[m.id].Head
		for _, a := range active {
			if a.id == m.id || a.repo != m.repo || len(job.Overlap(m.touches, a.touches, m.shared)) == 0 {
				continue
			}
			var files []string
			for _, f := range m.claimedFiles() {
				if slices.ContainsFunc(a.claimed(), func(g string) bool { return touches.Match(g, f) }) {
					files = append(files, f)
				}
			}
			if len(files) == 0 || s.Collided[collisionKey(m.id, a.id, shortHead(head))] {
				continue
			}
			out = append(out, Action{Kind: Collision, ID: m.id, Reason: CollisionDetail(m.id, a.id, head, files)})
		}
	}
	return out
}

// CollisionDetail is the event detail of a Collision: "<NNNNN>'s diff now reaches <MMMMM>'s
// touches: <files> (head <sha>)", m the merging job and a the job released past it.
func CollisionDetail(m, a ticket.ID, head string, files []string) string {
	return fmt.Sprintf("%s's diff now reaches %s's touches: %s (head %s)", m, a, strings.Join(files, ", "), shortHead(head))
}

var collisionPattern = regexp.MustCompile(`^(\d+)'s diff now reaches (\d+)'s touches: .* \(head ([0-9a-f]+)\)$`)

// Collided finds the collisions the event log already has (CollisionDetail), by pair and head, so
// a pass or a restart never logs one twice.
func Collided(evs []events.Event) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		if e.Actor != string(ticket.Rotor) {
			continue
		}
		if m := collisionPattern.FindStringSubmatch(e.Detail); m != nil {
			out[m[1]+" "+m[2]+" "+m[3]] = true
		}
	}
	return out
}

func collisionKey(m, a ticket.ID, head string) string {
	return m.String() + " " + a.String() + " " + head
}

// shortHead is head cut to 12 characters, as a collision names it.
func shortHead(head string) string {
	if len(head) > 12 {
		return head[:12]
	}
	return head
}

// GitFacts are what git says about a job's branch and worktree. Observe gathers them, so
// Decide stays pure.
type GitFacts struct {
	// Branch is the job's local branch, "" if it doesn't exist.
	Branch string
	// Dirty is set when the job's worktree has uncommitted changes.
	Dirty bool
	// Commits counts the commits on Branch beyond its base (gitx.Git.Unmerged).
	Commits int
	// Changed are the files the job's branch adds, changes or deletes since it forked from its
	// repo's <remote>/<default> (gitx.Git.DiffFiles), and Head its tip, gathered only for a job in
	// merging whose repo has diff_holds on. Diffed is set when git told them: without it the job
	// holds others by its declared touches.
	Changed []string
	Head    string
	Diffed  bool
	// Err is set when git couldn't tell: the leftovers then count as unsafe.
	Err string
}

// Leftovers is what of a job is still around from an earlier worker: its terminals (worker,
// graders, reviewers and judge, finished ones included), its worktree, its review worktrees and
// its branch.
type Leftovers struct {
	Terminals []hc.Terminal
	// Worktree is the job's worktree, "" if git has none.
	Worktree string
	// Reviews are the job's review worktrees git has (dispatch.ReviewWorktrees). Detached at a
	// commit, they hold no work: they are always safe to reap.
	Reviews []string
	GitFacts
}

// Blocks reports whether anything is left that a dispatch would trip over: a terminal or a
// worktree. A branch on its own is checked out again by the next dispatch.
func (l Leftovers) Blocks() bool {
	return len(l.Terminals) > 0 || l.Worktree != "" || len(l.Reviews) > 0
}

// Empty reports whether nothing at all is left, not even a branch.
func (l Leftovers) Empty() bool { return !l.Blocks() && l.Branch == "" }

// String lists the leftovers: "terminal t169, tab 3, worktree /wt/00004, branch rotor/00004-x".
func (l Leftovers) String() string { return strings.Join(l.Items(), ", ") }

// Items are the leftovers one by one: "terminal t169", "tab 3", "worktree /wt/00004", ...
func (l Leftovers) Items() []string {
	var parts []string
	for _, term := range l.Terminals {
		parts = append(parts, "terminal "+term.Address)
		if tab := term.Label(app.LabelTab); tab != "" && !slices.Contains(parts, "tab "+tab) {
			parts = append(parts, "tab "+tab)
		}
	}
	if l.Worktree != "" {
		parts = append(parts, "worktree "+l.Worktree)
	}
	for _, p := range l.Reviews {
		parts = append(parts, "review worktree "+p)
	}
	if l.Branch != "" {
		parts = append(parts, "branch "+l.Branch)
	}
	return parts
}

// Unsafe says what of l may hold work, so that only a person may reap it: a live terminal,
// uncommitted changes in the worktree, commits on the branch, or git not saying. Exited terminals,
// their tabs, and a clean worktree on a branch with no commits of its own are safe to reap.
func (l Leftovers) Unsafe() []string {
	var out []string
	for _, term := range l.Terminals {
		if term.Live() {
			out = append(out, "terminal "+term.Address+" is live")
		}
	}
	if l.Worktree != "" && l.Dirty {
		out = append(out, "worktree has uncommitted changes")
	}
	if l.Commits > 0 {
		out = append(out, fmt.Sprintf("branch has %d commit%s", l.Commits, plural(l.Commits, "s")))
	}
	if l.Err != "" {
		out = append(out, "git: "+l.Err)
	}
	return out
}

// HoldReason is a leftover hold in a few words, for a job readied some other way than a retry
// (a retried job resumes on its own leftovers): the first of l's unsafe leftovers and the fix,
// "old worker t29j live: reap it, or fail and retry to resume", "branch has 3 commits: reap it
// (backed up), or fail and retry to resume".
func (l Leftovers) HoldReason() string {
	var first string
	for _, term := range l.Terminals {
		if term.Live() {
			first = "old " + terminalRole(term) + " " + term.Address + " live"
			break
		}
	}
	switch {
	case first != "":
	case l.Worktree != "" && l.Dirty:
		first = "worktree has uncommitted changes"
	case l.Commits > 0:
		first = fmt.Sprintf("branch has %d commit%s", l.Commits, plural(l.Commits, "s"))
	case l.Err != "":
		first = "git can't tell: " + l.Err
	default:
		first = "left over from an earlier worker"
	}
	fix := "reap it"
	if l.Commits > 0 {
		fix += " (backed up)"
	}
	return first + ": " + fix + ", or fail and retry to resume"
}

// terminalRole names what a job's terminal is in a hold's reason: its role label (worker,
// grader, reviewer, judge), "worker" when it has none (the recorded worker's address).
func terminalRole(term hc.Terminal) string {
	if role := term.Label(hc.LabelRole); role != "" {
		return role
	}
	return hc.RoleWorker
}

// leftoversHold returns what of ready unit u is still around, and whether it holds u's dispatch: it
// blocks (Leftovers.Blocks), unless u is a retry whose branch is still there, which resumes on its
// own leftovers. The dispatch loop and the share demand both ask it.
func (s State) leftoversHold(u unit) (Leftovers, bool) {
	left := s.leftovers(u)
	return left, left.Blocks() && (!s.Retries[u.id] || left.Branch == "")
}

// leftovers returns what of u is still around.
func (s State) leftovers(u unit) Leftovers {
	return Leftovers{Terminals: s.terminals(u), Worktree: s.worktree(u), Reviews: s.Reviews[u.id], GitFacts: s.Git[u.id]}
}

// gradersBusy reports whether a grading step on f has nothing to do yet: every grader (one per
// ticket, or one for the whole unit, grade.Subjects) is
// either still at it or already graded this round, and at least one is still at it. A busy grader
// judging the job itself (a whole-unit grader, or a per-ticket job's verify gate, which runs
// before its tickets' graders start) is enough. An idle or exited grader leaves the next step to
// the grade hook, which tells a finished turn from a stale idle.
func (s State) gradersBusy(f *job.Job) bool {
	terms := s.terminals(jobUnit(s.Config, f))
	busy := false
	for _, id := range grade.Subjects(f) {
		switch {
		case slices.ContainsFunc(terms, func(term hc.Terminal) bool {
			return isGrader(term) && term.Label(hc.LabelGrades) == id.String() && grade.Busy(term)
		}):
			if id.IsJob() {
				return true
			}
			busy = true
		case !s.Graded[id]:
			return false
		}
	}
	return busy
}

// gradersStarted reports whether everything f's graders judge (grade.Subjects) has had a grader
// this round, so a grading step
// only collects verdicts (or, for an unusable one, retries its grader once).
func (s State) gradersStarted(f *job.Job) bool {
	for _, id := range grade.Subjects(f) {
		if !s.Graded[id] && !s.GraderStarted[id] {
			return false
		}
	}
	return true
}

// reviewersBusy reports whether job f has review terminals (reviewers or the judge) and every one
// of them is busy. An idle or exited one leaves the next step to the review hook, which tells a
// finished turn from a stale idle.
func (s State) reviewersBusy(f *job.Job) bool {
	n := 0
	for _, term := range s.terminals(jobUnit(s.Config, f)) {
		if role := term.Label(hc.LabelRole); role != hc.RoleReviewer && role != hc.RoleJudge {
			continue
		}
		if !grade.Busy(term) {
			return false
		}
		n++
	}
	return n > 0
}

// brickedWorker is, for an in-progress unit whose live worker the account hold left with a session
// that can't carry on (limit.State.Bricked), that worker.
func (s State) brickedWorker(u unit) (limit.Agent, bool) {
	if u.worker == "" {
		return limit.Agent{}, false
	}
	return s.Limit.Bricked(u.worker)
}

// deadWorker says how u's worker died, or "" if one is alive.
func (s State) deadWorker(u unit) string {
	var last *hc.Terminal
	for _, term := range s.terminals(u) {
		if term.Judges() {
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

// Redispatches counts each job's redispatches (under its ticket.JobID) in the event log
// since it last went ready → in-progress.
func Redispatches(evs []events.Event) map[ticket.ID]int {
	n := map[ticket.ID]int{}
	in := string(ticket.InProgress)
	for _, e := range evs {
		serial, err := job.ParseSerial(e.Ticket)
		if err != nil {
			continue
		}
		id := ticket.JobID(serial)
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

// Retries finds the jobs (under their ticket.JobID) whose last move into ready in the event log
// came from failed: a person's retry (rotor job retry, rotor job ready, board key R). A dispatch
// resumes them on their branch and worktree.
func Retries(evs []events.Event) map[ticket.ID]bool {
	out := map[ticket.ID]bool{}
	ready := string(ticket.Ready)
	for _, e := range evs {
		if e.To != ready || e.From == ready {
			continue
		}
		serial, err := job.ParseSerial(e.Ticket)
		if err != nil {
			continue
		}
		if id := ticket.JobID(serial); e.From == string(ticket.Failed) {
			out[id] = true
		} else {
			delete(out, id)
		}
	}
	return out
}

func plural(n int, suffix string) string {
	if n == 1 {
		return ""
	}
	return suffix
}
