package reconcile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/ticket"
)

// Effects carries out actions. Live is the real one; tests use fakes. Every action takes a job,
// as its ticket.JobID.
type Effects interface {
	// Dispatch starts a worker on a ready job; resume carries on a retried job on its branch.
	Dispatch(ctx context.Context, id ticket.ID, resume bool) error
	Redispatch(ctx context.Context, id ticket.ID, reason string) error
	// Replace replaces a job's live worker whose session can't carry on after the account hold,
	// on the same branch and worktree, without counting a redispatch.
	Replace(ctx context.Context, id ticket.ID, reason string) error
	// Reap removes what a done job left behind and describes it ("" if nothing was there).
	Reap(ctx context.Context, id ticket.ID) (string, error)
	Fail(ctx context.Context, id ticket.ID, reason string) error
}

// Grader takes the next grading step on a grading job (grade.Grader): start graders,
// or act on their verdicts. It returns a detail for the event log, or "" when it did nothing worth logging.
type Grader interface {
	Grade(ctx context.Context, id ticket.ID) (string, error)
}

// Reviewer takes the next code review step on a job in review (review.Stage): start reviewers or
// the judge, collect their output, or act on the report. It returns a detail for the event log, or
// "" when it did nothing worth logging.
type Reviewer interface {
	Review(ctx context.Context, id ticket.ID) (string, error)
}

// MergeWatcher takes the next merge-policy step on a merging job (merge.Watcher):
// opens its PR, moves it when the PR is merged or closed, or (merge_policy local) says it waits to be
// accepted. WatchFailed moves a failed job to done when its PR was merged outside rotor. Both return
// a detail for the event log, or "" when nothing changed.
type MergeWatcher interface {
	WatchMerge(ctx context.Context, id ticket.ID) (string, error)
	WatchFailed(ctx context.Context, id ticket.ID) (string, error)
}

// AnswerRelay hands over answers that waited because their worker was busy or gone.
// A pass runs it after its actions and reports each answer it delivered or dropped, as an outcome
// of kind DeliverAnswer; it logs them itself.
type AnswerRelay interface {
	DeliverAnswers(ctx context.Context) []Outcome
}

// DeliverAnswer is the kind of an AnswerRelay outcome.
const DeliverAnswer Kind = "deliver-answer"

// EscalationRelay queues escalations to mgmt and delivers waiting ones. A pass runs it after the
// answers and reports what it delivered or dropped, as outcomes of kind Escalate; it logs them
// itself. Because it derives escalations from the job files and event log, it sees every
// failure, whichever code path made it.
type EscalationRelay interface {
	Escalate(ctx context.Context) []Outcome
}

// Escalate is the kind of an EscalationRelay outcome. Its Reason names the escalation.
const Escalate Kind = "escalate"

// Git is what a pass asks git (gitx.Git does it): the repository's worktrees, and facts about the
// branches of jobs that have one.
type Git interface {
	Worktrees(ctx context.Context, dir string) ([]string, error)
	BranchExists(ctx context.Context, dir, branch string) (bool, error)
	// Dirty reports uncommitted changes in a worktree, untracked files included.
	Dirty(ctx context.Context, dir string) (bool, error)
	// Unmerged counts a branch's commits beyond its base.
	Unmerged(ctx context.Context, dir, branch string) (int, error)
	// Remote and DefaultBranch find a repository's base (merge.Resolve's): its remote, "" if
	// none, and its default branch.
	Remote(ctx context.Context, dir string) (string, error)
	DefaultBranch(ctx context.Context, dir, remote string) (string, error)
	// Rev returns the commit ref points at.
	Rev(ctx context.Context, dir, ref string) (string, error)
	// DiffFiles lists the files branch adds, changes or deletes since it forked from base.
	DiffFiles(ctx context.Context, dir, base, branch string) ([]string, error)
}

// Live carries out actions with a Dispatcher and job transitions.
type Live struct {
	D *dispatch.Dispatcher
}

// Dispatch starts a worker on a ready job, or with resume carries on a retried one on its branch
// and worktree, naming the review report in its prompt.
func (l Live) Dispatch(ctx context.Context, id ticket.ID, resume bool) error {
	var err error
	if resume {
		_, err = l.D.ResumeJob(ctx, id.Job, review.ReportPath(l.D.Config.Data, id.Job))
	} else {
		_, err = l.D.DispatchJob(ctx, id.Job)
	}
	return err
}

// Redispatch replaces a job's dead worker on the same branch.
func (l Live) Redispatch(ctx context.Context, id ticket.ID, reason string) error {
	_, err := l.D.RedispatchJob(ctx, id.Job, reason)
	return err
}

// Replace replaces a job's bricked worker ((*dispatch.Dispatcher).ReplaceJob).
func (l Live) Replace(ctx context.Context, id ticket.ID, reason string) error {
	_, err := l.D.ReplaceJob(ctx, id.Job, reason)
	return err
}

// Reap removes a done job's terminals, tabs, worktree and branch, and then its PR snapshot.
func (l Live) Reap(ctx context.Context, id ticket.ID) (string, error) {
	res, err := l.D.Reap(ctx, id.Job, false)
	if err == nil {
		err = merge.RemovePRSnapshot(l.D.Config.Data, id)
	}
	var parts []string
	if len(res.Terminals) > 0 {
		parts = append(parts, "terminals "+strings.Join(res.Terminals, " "))
	}
	if len(res.Tabs) > 0 {
		parts = append(parts, "tabs "+strings.Join(res.Tabs, " "))
	}
	if res.Worktree != "" {
		parts = append(parts, "worktree "+filepath.Base(res.Worktree))
	}
	for _, p := range res.Reviews {
		parts = append(parts, "review worktree "+filepath.Base(p))
	}
	if res.Branch != "" {
		parts = append(parts, "branch "+res.Branch)
	}
	if res.Digest != "" {
		parts = append(parts, res.Digest)
	}
	if res.Teardown != "" {
		parts = append(parts, res.Teardown)
	}
	if err == nil {
		if sync := l.syncDefault(ctx, res.Root); sync != "" {
			parts = append(parts, sync)
		}
	}
	return strings.Join(parts, ", "), err
}

// syncDefault fetches the default branch of the main checkout root (the reaped job's repo, else
// the project's) and fast-forwards it, now that a merged job may have moved it. It returns what
// happened for the reap's detail: "" when up to date or there is no remote, and a warning, never
// an error, when git fails.
func (l Live) syncDefault(ctx context.Context, root string) string {
	g := l.D.Git
	if root == "" {
		root = l.D.Config.Root
	}
	remote, err := g.Remote(ctx, root)
	if err != nil || remote == "" {
		return warnSync("", err)
	}
	def, err := g.DefaultBranch(ctx, root, remote)
	if err != nil {
		return warnSync("", err)
	}
	fctx, cancel := context.WithTimeout(ctx, dispatch.FetchTimeout)
	err = g.Fetch(fctx, root, remote, def)
	cancel()
	if err != nil {
		return warnSync(def, err)
	}
	res, err := g.FastForward(ctx, root, remote, def)
	if err != nil {
		return warnSync(def, err)
	}
	return res.String()
}

// warnSync words a failed sync of branch for the reap's detail; "" when err is nil.
func warnSync(branch string, err error) string {
	if err == nil {
		return ""
	}
	if branch == "" {
		branch = "default branch"
	}
	return "warning: fast-forward " + branch + ": " + gitx.FirstLine(err.Error())
}

// Fail moves an in-progress job to failed.
func (l Live) Fail(_ context.Context, id ticket.ID, reason string) error {
	_, _, err := job.Transition(l.D.Config.Data, job.Request{
		Serial: id.Job, From: ticket.InProgress, To: ticket.Failed, Actor: ticket.Rotor, Detail: reason,
	})
	return err
}

// Outcome is an action a pass took and how it went.
type Outcome struct {
	Action
	Err error
}

// Pass reports one reconcile pass.
type Pass struct {
	At   time.Time
	Took time.Duration
	// Err is set when the pass couldn't observe the project; it then took no actions.
	Err error
	// Done are the actions the pass took.
	Done []Outcome
	// Next are the actions the state after the pass still calls for: what the next pass will do.
	// Waiting are the jobs held back, Goals the goals whose tick is held back.
	Next    []Action
	Waiting []Wait
	Goals   []Wait
	// Wake is when the next pass is due with nothing to prompt it (Decision.Wake), zero for none.
	Wake time.Time
	// RecordErr is a failure to write the decision to RecordPath.
	RecordErr error
}

// Default timings.
const (
	DefaultResync   = 60 * time.Second
	DefaultDebounce = 250 * time.Millisecond
)

// Reconciler runs passes for one project. Use one per board, from one goroutine.
type Reconciler struct {
	Config  config.Config
	Core    hc.API
	Git     Git
	Effects Effects
	// Grader, Reviewer and Merger are the grade, review and merge hooks; nil leaves those steps
	// out.
	Grader   Grader
	Reviewer Reviewer
	Merger   MergeWatcher
	// Answers delivers waiting answers; nil leaves that step out.
	Answers AnswerRelay
	// Escalations tells mgmt about failures and finished jobs; nil leaves that step out.
	Escalations EscalationRelay
	// Director starts, collects and measures goal directors' ticks; nil leaves ticks and measures
	// out (goal holds and budget warnings are still planned).
	Director Director
	// Ship builds and delivers the default branch of each repo with [ship] on; nil leaves shipping
	// out.
	Ship ShipHook

	// Progress, if set, hears of each action as it starts (running true) and once it has ended, so
	// a board knows when quitting would cut one short. It is called from Pass's goroutine.
	Progress func(a Action, running bool)

	// SlotBusy, if set, replaces the [slots] busy probe (dispatch.SlotBusy) in Observe.
	SlotBusy slot.BusyFunc

	// Now is the clock (default time.Now).
	Now func() time.Time
	// Resync is how often a pass runs with no event to prompt it (default DefaultResync).
	Resync time.Duration
	// Debounce is how long Run lets triggers settle before a pass (default DefaultDebounce).
	Debounce time.Duration

	mu      sync.Mutex
	backoff map[ticket.ID]failure
	// goalBackoff backs off a goal whose tick, collection or measure failed, by slug.
	goalBackoff map[string]failure
	// parkedFail backs off a job whose parked feedback failed to send (deliverParked).
	parkedFail map[ticket.ID]time.Time
	// shipBackoff backs off a repo whose ship action failed, by repo name.
	shipBackoff map[string]failure

	// last is the last Record written (or read back at the first pass, when loaded is set).
	last   *Record
	loaded bool

	// spend caches what goalSpend read of transcripts and digests between passes.
	spend *cost.SpendCache
}

type failure struct {
	n     int
	until time.Time
}

// Backoff after a failed action: 30s, doubling per failure up to 10m.
const (
	backoffBase = 30 * time.Second
	backoffMax  = 10 * time.Minute
)

// data is the project's data directory: its jobs and rotor's state.
func (r *Reconciler) data() string { return r.Config.Data }

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Observe reads the project into a State.
func (r *Reconciler) Observe(ctx context.Context) (State, error) {
	data := r.data()
	store, err := job.Load(data)
	if err != nil {
		return State{}, err
	}
	evs, err := events.Read(data)
	if err != nil {
		// Without the log, redispatches can't be counted: better to wait than to redispatch again.
		return State{}, err
	}
	wts, err := projectWorktrees(ctx, r.Git, r.Config)
	if err != nil {
		return State{}, err
	}
	reviews := reviewWorktrees(r.Config, store.Jobs, wts)
	wts = jobWorktrees(r.Config, store.Jobs, wts)
	s := State{
		Config: r.Config, Jobs: store.Jobs, Worktrees: wts, Reviews: reviews, Redispatches: Redispatches(evs), Retries: Retries(evs),
		Now: r.now(), Grading: r.Grader != nil, Reviewing: r.Reviewer != nil, Merging: r.Merger != nil, Backoff: map[ticket.ID]time.Time{},
		Directing: r.Director != nil, GoalBackoff: map[string]time.Time{},
	}
	s.Graded, s.GraderStarted = graded(data, store.Jobs, evs)
	s.ReviewStarted = reviewStarted(r.Config, store.Jobs, evs)
	s.Collided = Collided(evs)
	if s.Merging {
		s.FailedChecks = failedChecks(data, store.Jobs)
	}
	goals, problems, err := goal.List(data)
	if err != nil {
		// Without the goals, shares and holds can't be told: better to wait than to start a held
		// goal's job.
		return State{}, err
	}
	s.Goals = goalFacts(goals, problems, store.Jobs, r.Config.AdhocWeight)
	r.goalSpend(&s.Goals, goals, store.Jobs, evs)
	_, s.Paused, err = pause.Read(data)
	if err != nil && !s.Paused {
		return State{}, err
	}
	if s.Limit, err = limit.Read(data); err != nil && !s.Limit.Up() {
		return State{}, err
	}
	probe := !s.Paused && !s.Limit.Holds(s.Now) && len(s.active()) < r.Config.MaxWorkers
	if s.Slots, err = slotFacts(ctx, r.Config, store.Jobs, r.SlotBusy, probe); err != nil {
		return State{}, err
	}
	s.Terminals, s.CoreErr = r.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: r.Config.Project,
	}})
	// After the terminals: a job with only an exited worker left still needs its branch checked.
	s.Git = gitFacts(ctx, r.Git, r.Config, s)
	if s.CoreErr == nil {
		r.directorFacts(ctx, &s, goals, store.Jobs, evs)
	}
	r.shipFacts(ctx, &s)
	s.ShipBackoff = map[string]time.Time{}
	r.mu.Lock()
	for repo, f := range r.shipBackoff {
		s.ShipBackoff[repo] = f.until
	}
	for id, f := range r.backoff {
		s.Backoff[id] = f.until
	}
	for slug, f := range r.goalBackoff {
		s.GoalBackoff[slug] = f.until
	}
	r.mu.Unlock()
	return s, nil
}

// failedChecks is when each of jobs that has a failed-PR check is next due it (State.FailedChecks).
func failedChecks(data string, jobs []*job.Job) map[ticket.ID]time.Time {
	out := map[ticket.ID]time.Time{}
	for _, f := range jobs {
		if at, ok := merge.FailedCheckAt(data, f); ok {
			out[ticket.JobID(f.Serial)] = at
		}
	}
	return out
}

// goalSpend fills g's Spend with each sharing goal's live spend, read through the Reconciler's
// cache so a pass summarises only the transcripts that changed. A goal whose spend can't be read
// gets a SpendErr instead: spend never stops a pass.
func (r *Reconciler) goalSpend(g *GoalFacts, goals []*goal.Goal, jobs []*job.Job, evs []events.Event) {
	if !g.On {
		return
	}
	r.mu.Lock()
	if r.spend == nil {
		r.spend = cost.NewSpendCache(cost.ConfigDir(), r.data())
		r.spend.Fresh, r.spend.Now = cost.SpendFresh, r.now
	}
	cache := r.spend
	r.mu.Unlock()
	g.Spend, g.SpendErr = map[string]cost.Spend{}, map[string]string{}
	for _, gl := range goals {
		if !gl.Status.Shared() {
			continue
		}
		sp, err := cost.GoalSpend(evs, cost.Goal{Slug: gl.Slug, Jobs: job.GoalSerials(jobs, gl.Slug)}, cache)
		if err != nil {
			g.SpendErr[gl.Slug] = err.Error()
			continue
		}
		g.Spend[gl.Slug] = sp
	}
}

// slotFacts gathers SlotFacts for cfg's project: the jobs whose worktree holds a slot, and how
// many slots are free (claimed by no record, not busy by busy, dispatch.SlotBusy when nil),
// probing only as many as the ready jobs that need one could use, plus the one a reviewed job
// leaves for code review. Nothing is probed while no agent can start (paused, the account hold
// up) or max_workers jobs are active.
func slotFacts(ctx context.Context, cfg config.Config, jobs []*job.Job, busy slot.BusyFunc, probe bool) (SlotFacts, error) {
	sl := cfg.Slots
	if !sl.Enabled() {
		return SlotFacts{}, nil
	}
	recs, err := slot.List(cfg.Data)
	if err != nil {
		return SlotFacts{}, err
	}
	sf := SlotFacts{On: true, Range: sl.String(), Held: map[ticket.ID]bool{}}
	need := 0
	for _, f := range jobs {
		if f.Status != ticket.Ready {
			continue
		}
		u := jobUnit(cfg, f)
		if slices.ContainsFunc(u.worktrees, func(wt string) bool { _, ok := slot.Find(recs, wt); return wt != "" && ok }) {
			sf.Held[u.id] = true
			continue
		}
		need++
	}
	if need == 0 {
		return sf, nil
	}
	if !probe {
		// No dispatch can start this pass: what holds it (pause, the hold, max_workers) says so,
		// not a slot.
		sf.Free = need + 1
		return sf, nil
	}
	if busy == nil {
		busy = dispatch.SlotBusy(cfg)
	}
	sf.Free = slot.FreeCount(ctx, sl.Min, sl.Max, slot.Numbers(recs), busy, need+1)
	return sf, nil
}

// repoConfig is the config of job f's repo (config.Config.ForRepo), or cfg when the project has
// no repo of its name (readying refuses one; the job's dispatch reports it).
func repoConfig(cfg config.Config, f *job.Job) config.Config {
	rc, err := cfg.ForRepo(f.Repo)
	if err != nil {
		return cfg
	}
	return rc
}

// projectWorktrees lists the worktrees git knows in every repo of cfg's project.
func projectWorktrees(ctx context.Context, git Git, cfg config.Config) ([]string, error) {
	var out []string
	for _, r := range cfg.ProjectOf().Repos {
		wts, err := git.Worktrees(ctx, r.Config.Root)
		if err != nil {
			return nil, err
		}
		out = append(out, wts...)
	}
	return out, nil
}

// gitFacts gathers GitFacts for each job in s whose leftovers block a dispatch (terminals or a
// worktree): its branch's commits even when the worktree is gone, since reaping deletes the
// branch. Git failing for one job marks its facts (GitFacts.Err) rather than failing the pass.
// For a job in merging whose repo has diff_holds on it also gathers the branch's diff
// (diffFacts).
func gitFacts(ctx context.Context, git Git, cfg config.Config, s State) map[ticket.ID]GitFacts {
	out := map[ticket.ID]GitFacts{}
	bases := map[string]string{}
	for _, f := range s.jobs() {
		u := jobUnit(cfg, f)
		wt := s.worktree(u)
		if wt != "" || len(s.terminals(u)) > 0 || len(s.Reviews[u.id]) > 0 {
			out[u.id] = branchFacts(ctx, git, cfg, f, wt)
		}
		if f.Status == ticket.Merging && u.diffHolds {
			g := out[u.id]
			diffFacts(ctx, git, repoConfig(cfg, f), f, bases, &g)
			out[u.id] = g
		}
	}
	return out
}

// diffFacts fills in g's Changed and Head for job f's branch in its repo rc, diffed against the
// repo's <remote>/<default> (its default branch when it has no remote), the base merging works
// against. bases caches each repo's base by its root. A git failure leaves g.Diffed unset, so the
// job holds by its declared touches.
func diffFacts(ctx context.Context, git Git, rc config.Config, f *job.Job, bases map[string]string, g *GitFacts) {
	base, ok := bases[rc.Root]
	if !ok {
		base = repoBase(ctx, git, rc.Root)
		bases[rc.Root] = base
	}
	if base == "" {
		return
	}
	ref := "refs/heads/" + cmp.Or(f.Branch, dispatch.JobPlanFor(rc, f).Branch)
	head, err := git.Rev(ctx, rc.Root, ref)
	if err != nil || head == "" {
		return
	}
	files, err := git.DiffFiles(ctx, rc.Root, base, ref)
	if err != nil {
		return
	}
	g.Changed, g.Head, g.Diffed = files, head, true
}

// repoBase is the ref a repo's job branches are diffed against: refs/remotes/<remote>/<default>,
// or refs/heads/<default> with no remote; "" when git can't tell.
func repoBase(ctx context.Context, git Git, root string) string {
	remote, err := git.Remote(ctx, root)
	if err != nil {
		return ""
	}
	def, err := git.DefaultBranch(ctx, root, remote)
	if err != nil || def == "" {
		return ""
	}
	if remote == "" {
		return "refs/heads/" + def
	}
	return "refs/remotes/" + remote + "/" + def
}

// branchFacts asks git about job f's branch in its repo, and its worktree at wt unless wt is "".
func branchFacts(ctx context.Context, git Git, cfg config.Config, f *job.Job, wt string) GitFacts {
	cfg = repoConfig(cfg, f)
	var g GitFacts
	var errs []error
	if wt != "" {
		var err error
		g.Dirty, err = git.Dirty(ctx, wt)
		errs = append(errs, err)
	}
	branch := f.Branch
	if branch == "" {
		branch = dispatch.JobPlanFor(cfg, f).Branch
	}
	ok, err := git.BranchExists(ctx, cfg.Root, branch)
	errs = append(errs, err)
	if ok {
		g.Branch = branch
		g.Commits, err = git.Unmerged(ctx, cfg.Root, branch)
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		g.Err = err.Error()
	}
	return g
}

// JobLeftovers is what of job f is still around, by the same check a pass makes before
// it dispatches f, with the branch looked up even when there is no worktree. The board lists it
// before it reaps.
func JobLeftovers(ctx context.Context, cfg config.Config, core hc.API, git Git, f *job.Job) (Leftovers, error) {
	terms, err := core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{hc.LabelProject: cfg.Project}})
	if err != nil {
		return Leftovers{}, err
	}
	wts, err := git.Worktrees(ctx, repoConfig(cfg, f).Root)
	if err != nil {
		return Leftovers{}, err
	}
	u := jobUnit(cfg, f)
	reviews := reviewWorktrees(cfg, []*job.Job{f}, wts)
	s := State{Config: cfg, Jobs: []*job.Job{f}, Terminals: terms, Worktrees: jobWorktrees(cfg, []*job.Job{f}, wts), Reviews: reviews}
	s.Git = map[ticket.ID]GitFacts{u.id: branchFacts(ctx, git, cfg, f, s.worktree(u))}
	return s.leftovers(u), nil
}

// jobWorktrees cleans wts, the worktrees git lists, and adds each of jobs' worktree paths that is
// one of them by another spelling (dispatch.HasWorktree): git lists resolved paths, and a
// worktree reached through a symlink must still match in the pure plan.
func jobWorktrees(cfg config.Config, jobs []*job.Job, wts []string) []string {
	for i, p := range wts {
		wts[i] = filepath.Clean(p)
	}
	listed := wts
	for _, f := range jobs {
		for _, p := range jobUnit(cfg, f).worktrees {
			if p = filepath.Clean(p); p != "." && !slices.Contains(wts, p) && dispatch.HasWorktree(listed, p) {
				wts = append(wts, p)
			}
		}
	}
	return wts
}

// reviewWorktrees finds each job's review worktrees among wts, the worktrees git lists
// (dispatch.ReviewWorktrees), so the plan stays pure.
func reviewWorktrees(cfg config.Config, jobs []*job.Job, wts []string) map[ticket.ID][]string {
	out := map[ticket.ID][]string{}
	for _, f := range jobs {
		if p := dispatch.ReviewWorktrees(repoConfig(cfg, f), f.Serial, wts); len(p) > 0 {
			out[ticket.JobID(f.Serial)] = p
		}
	}
	return out
}

// graded finds what the graders of grading jobs judge (grade.Subjects: their tickets, or the
// job itself for a whole-unit grade) whose verdict this round is collected, and those that
// have had a grader this round. A record that can't be read counts as neither: the grading
// step then reports it.
func graded(data string, jobs []*job.Job, evs []events.Event) (done, started map[ticket.ID]bool) {
	done, started = map[ticket.ID]bool{}, map[ticket.ID]bool{}
	for _, f := range jobs {
		if f.Status != ticket.Grading {
			continue
		}
		round := grade.RoundOf(evs, ticket.JobID(f.Serial))
		for _, id := range grade.Subjects(f) {
			if ok, _ := grade.Graded(data, id, round); ok {
				done[id] = true
			}
			if rec, err := grade.LoadGraderRecord(data, id); err == nil && rec.Terminal != "" && rec.Round == round {
				started[id] = true
			}
		}
	}
	return done, started
}

// reviewStarted finds the jobs in review whose round has started every agent it needs so far:
// every enabled reviewer, and the judge once they have all finished. A record that can't be read
// counts as not started: the review step then reports it.
func reviewStarted(cfg config.Config, jobs []*job.Job, evs []events.Event) map[ticket.ID]bool {
	out := map[ticket.ID]bool{}
	for _, f := range jobs {
		if f.Status != ticket.Review {
			continue
		}
		round := review.RoundOf(evs, f.Serial)
		started := func(name string) (review.Record, bool) {
			rec, err := review.LoadRecord(cfg.Data, f.Serial, name)
			return rec, err == nil && rec.Round == round && rec.State != ""
		}
		all, finished := true, true
		for _, r := range repoConfig(cfg, f).Reviewers() {
			rec, ok := started(r.Name)
			all = all && ok
			finished = finished && ok && rec.State != review.Running
		}
		if _, ok := started(review.Judge); all && (!finished || ok) {
			out[ticket.JobID(f.Serial)] = true
		}
	}
	return out
}

// Pass runs one pass: observe, plan, act, and observe again to report what's next.
func (r *Reconciler) Pass(ctx context.Context) Pass {
	p := Pass{At: r.now()}
	defer func() { p.Took = r.now().Sub(p.At) }()
	s, err := r.Observe(ctx)
	if err != nil {
		p.Err = err
		return p
	}
	if s.CoreErr != nil {
		p.Err = fmt.Errorf("core: %w", s.CoreErr)
		return p
	}
	// An agent that went idle on an API refusal raises the account hold before anything is
	// planned, so this pass already starts no agent into it.
	if err := r.resumeAgents(ctx, s); err != nil {
		p.Done = append(p.Done, Outcome{Kind: ResumeAgents, Err: err})
	}
	if err := r.watchTurns(s); err != nil {
		p.Done = append(p.Done, Outcome{Kind: WatchTurns, Err: err})
	}
	if l, err := limit.Read(r.data()); err == nil || l.Up() {
		s.Limit = l
	}
	// A worker that went idle with mail its hooks never handed over is pointed at it.
	if err := r.deliverMail(ctx, s); err != nil {
		p.Done = append(p.Done, Outcome{Kind: DeliverMail, Err: err})
	}
	// A resumed goal's worker gets the feedback a send-back parked while the goal was held.
	if err := r.deliverParked(ctx, s); err != nil {
		p.Done = append(p.Done, Outcome{Kind: DeliverParked, Err: err})
	}
	for _, a := range Plan(s) {
		if ctx.Err() != nil {
			break
		}
		// A pause or a hold that lands mid-pass (a grading step's refused grader raises one)
		// holds back what this pass planned without it and hasn't started yet, if it can start an
		// agent; the next pass plans what they allow.
		if a.Kind.mayStartAgent() && r.heldSince(s) {
			continue
		}
		if r.Progress != nil {
			r.Progress(a, true)
		}
		var err error
		if a.Goal != "" {
			err = r.executeGoal(ctx, a)
		} else if a.Kind.previewKind() {
			err = r.executePreview(ctx, a)
		} else if a.Repo != "" {
			err = r.executeShip(ctx, a)
		} else {
			err = r.execute(ctx, a)
		}
		if r.Progress != nil {
			r.Progress(a, false)
		}
		p.Done = append(p.Done, Outcome{Action: a, Err: err})
	}
	if r.Answers != nil && ctx.Err() == nil {
		p.Done = append(p.Done, r.Answers.DeliverAnswers(ctx)...)
	}
	if r.Escalations != nil && ctx.Err() == nil {
		p.Done = append(p.Done, r.Escalations.Escalate(ctx)...)
	}
	if s, err = r.Observe(ctx); err != nil {
		p.Err = err
		return p
	}
	d := Decide(s)
	p.Next, p.Waiting, p.Goals, p.Wake = d.Actions, d.Waiting, d.Goals, d.Wake
	var rec Record
	rec, p.RecordErr = r.record(p)
	p.Waiting, p.Goals = rec.Waiting, rec.Goals
	return p
}

// heldSince reports whether a pause or the account hold that s, the state a pass planned from,
// didn't have now stops agents starting.
func (r *Reconciler) heldSince(s State) bool {
	if _, paused, _ := pause.Read(r.data()); paused && !s.Paused {
		return true
	}
	_, held, _ := limit.Held(r.data(), r.now())
	return held && !s.Limit.Holds(s.Now)
}

// execute carries out one action and logs it to the event log with actor rotor. Transitions log
// themselves; other actions are logged here, and a failure is logged and backs the job off.
func (r *Reconciler) execute(ctx context.Context, a Action) error {
	var detail string
	var err error
	switch a.Kind {
	case Dispatch:
		if err = r.Effects.Dispatch(ctx, a.ID, a.Resume); a.Reason != "" {
			detail = "dispatch: " + a.Reason
		}
	case Redispatch:
		err = r.Effects.Redispatch(ctx, a.ID, a.Reason)
	case Replace:
		if err = r.Effects.Replace(ctx, a.ID, a.Reason); err == nil {
			err = r.replaced(ctx, a.ID, a.Replaces)
		}
	case Fail:
		err = r.Effects.Fail(ctx, a.ID, "worker died: "+a.Reason)
	case Reap:
		if detail, err = r.Effects.Reap(ctx, a.ID); detail != "" {
			detail = "reap: " + detail
		}
	case Grade:
		if detail, err = r.Grader.Grade(ctx, a.ID); detail != "" {
			detail = "grade: " + detail
		}
	case Review:
		if detail, err = r.Reviewer.Review(ctx, a.ID); detail != "" {
			detail = "review: " + detail
		}
	case WatchMerge:
		if detail, err = r.Merger.WatchMerge(ctx, a.ID); detail != "" {
			detail = "merge: " + detail
		}
	case WatchFailed:
		if detail, err = r.Merger.WatchFailed(ctx, a.ID); detail != "" {
			detail = "merge: " + detail
		}
	case Collision:
		// It acts on no job: a failure to log it neither backs the job off nor clears its backoff.
		return events.Append(r.Config.Data, events.Event{Ticket: a.ID.String(), Actor: string(ticket.Rotor), Detail: a.Reason})
	default:
		err = fmt.Errorf("unknown action %q", a.Kind)
	}
	if err != nil {
		detail = fmt.Sprintf("%s failed: %v", a.Kind, err)
	}
	if detail != "" {
		logErr := events.Append(r.Config.Data, events.Event{Ticket: a.ID.String(), Actor: string(ticket.Rotor), Detail: detail})
		err = errors.Join(err, logErr)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.backoff == nil {
		r.backoff = map[ticket.ID]failure{}
	}
	if err == nil {
		delete(r.backoff, a.ID)
		return nil
	}
	f := r.backoff[a.ID]
	f.n++
	f.until = r.now().Add(min(backoffBase<<min(f.n-1, 8), backoffMax))
	r.backoff[a.ID] = f
	return err
}
