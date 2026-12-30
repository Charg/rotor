// Package reconcile is the loop that moves a project's jobs through the state machine.
//
// A pass observes the project (job and ticket files, event log, the core's terminals, git
// worktrees) into a State, asks the pure Plan for the actions that state calls for, and has an
// Effects carry them out. Plan has no side effects and reads nothing but its State, so it is
// table-tested; every effect lives behind Effects. A pass rebuilds its State from scratch, so it is
// idempotent and safe to run again after a restart.
//
// Facts the plan needs from git or the core are gathered in Observe so the plan stays pure: every
// repo's worktrees (projectWorktrees), matched to jobs with dispatch.HasWorktree (jobWorktrees,
// also in JobLeftovers), slots (State.Slots), diffs (State.diff) and logged collisions. Code that
// works one job takes its repo's config (repoConfig). The terminals of a job skip
// Terminal.Shapes().
//
// A pass starts with resumeAgents, then watchTurns (internal/limit), then deliverMail
// (dispatch.TellPending, logging MailDetail; none while the account hold holds), all before Plan.
// Any write under the data directory's jobs/, goals/ or state/ wakes the loop for another pass
// (run.go, relevant), so a record written during a pass is written only when its content changes,
// and a heartbeat field is refreshed at most every DefaultResync.
//
// Any failed → ready move is a retry: Observe reads it from the event log (Retries, State.Retries,
// beside Redispatches) and the plan emits a Dispatch with Resume set (dispatch.ResumeJob), so the
// retried job's own terminals, worktree, review worktrees and commits never hold it (WaitLeftover);
// with its branch gone its leftovers hold it as any job's, and overlap, max_workers, pause and
// backoff hold it as ever. A leftover hold, then, is of a job readied some other way: its
// Wait.Reason is Leftovers.HoldReason (the first unsafe leftover and the fix), which the board's
// held line shows, and Wait.Left and Wait.Unsafe list them all for the expanded pane.
//
// A ready job never starts while an active job's touches overlap its own (overlapping in plan.go,
// through unit.claimed). A repo's shared_touches (config.SharedTouches) are paths many jobs add to
// at once: jobs still declare them in their touches (the outside-touches check and the planner see
// them), but the overlap check leaves out every entry touches.Covered says the repo's shared globs
// cover: a plain path one matches, or an entry equal to one. A broader glob over a shared path
// still holds, and a Wait's Paths never names a covered entry. Overlap is the only thing shared
// touches change; conflicts on them go to the merge-time conflict send-back.
//
// With a repo's diff_holds on (config.DiffHolds, default off), an active job in merging holds a
// ready job only when its branch's real diff reaches the ready job's touches: a changed, added or
// deleted file (GitFacts.Changed, its own files that shared_touches cover left out) that one of the
// ready job's claimed globs matches (touches.Match); Wait.Paths then names those globs. Jobs in any
// other active status, and a merging job whose diff git couldn't give (GitFacts.Diffed unset), hold
// by declared touches. Observe gathers the diff (diffFacts: gitx.Git.DiffFiles of
// <remote>/<default>...refs/heads/<branch> in the job's repo, the default branch itself without a
// remote) only for those merging jobs. A dispatch that went ahead past such a job carries the
// action reason "released past <NNNNN>[, ...]: its diff misses our touches", which the executor
// logs as "dispatch: <reason>". Nothing stops or re-holds a released job: a later collision is the
// merge-time conflict send-back's.
//
// When a merging job's diff (GitFacts.Changed, diff_holds on) reaches the claimed touches of
// another active job of its repo whose declared touches overlap its own, the plan (collisions,
// pure) emits a Collision action on the merging job and the executor logs its reason, "<NNNNN>'s
// diff now reaches <MMMMM>'s touches: <files> (head <sha12>)" (CollisionDetail), as an event and
// nothing else: no record, no backoff. It is logged once per pair and head: Observe reads the
// logged ones back (Collided, State.Collided), so neither the next pass nor a restart repeats it.
//
// Failed jobs' PRs (step 2a, with the merge hook): a person may merge a failed job's PR by hand.
// Observe reads when each failed job with a PR is next due a check (State.FailedChecks,
// merge.FailedCheckAt, a record and no network), and the plan emits a WatchFailed action for each
// one due; the executor runs merge.Watcher.WatchFailed, which moves the job to done when the PR is
// merged, after keeping any work the PR lacks from the reap (its keepWork), and later passes reap it
// and unblock its dependents. It starts no agent, so neither pause
// nor the account hold holds it. Decision.Wake (Pass.Wake) is when the next check comes due, and
// Run arms its timer to it.
//
// The plan holds a dispatch with no free slot as WaitSlots (internal/slot), and every
// agent-starting action as WaitLimited while the account hold holds.
//
// Goals share max_workers (share.go). Observe gathers GoalFacts (goalFacts: goal.List, each job's
// goal field, config's adhoc_weight); with no goal active, held or confirm (goal.Status.Shared)
// GoalFacts.On is unset and Decide dispatches exactly as without goals. Otherwise goal.Shares
// splits max_workers by weight between those goals and ad-hoc jobs (goal.AdHoc: jobs of no goal,
// or of a draft, done or abandoned one). In the dispatch loop, after the blocker check: a held
// goal's ready job waits as WaitGoal (before leftovers, overlap and the rest); then leftovers,
// overlap and max_workers hold as ever; then a goal under its share dispatches, and one at or
// over it borrows an idle slot only when more slots are free than the other goals are owed (each
// goal under its share is owed min(share - active, its dispatchable ready jobs), demand), else it
// waits as WaitShare (ShareReason); slots, pause, the hold and backoff come after. Nothing is
// preempted: a borrowed slot returns when its job leaves the active statuses, and the goal owed
// it takes it first. A goal whose share rounds to 0 runs only on borrowed slots (doctor warns).
//
// A held goal's jobs start no worker: besides their ready jobs, an in-progress job's dead or
// bricked worker isn't replaced (WaitGoal, step 4; one past MaxRedispatches still fails). Grading,
// review and merging go on, and their send-backs park the feedback (dispatch.TellJob,
// dispatch.Parked) instead of telling the worker. Once the goal is no longer held (active again, or
// abandoned: it asks goal.Holding, not GoalFacts), deliverParked (parked.go, each pass before Plan
// beside deliverMail, none while the account hold holds, a failed send backed off) tells a live
// worker its parked feedback (marked with ticket.MarkSending first, cleared once told, logged as
// ParkedDeliveredDetail); a dead one's replacement gets it in its first prompt. A goal whose goal.md
// can't be read (goal.List's problems) counts as held, as it might be.
//
// Observe also fills each sharing goal's live spend (GoalFacts.Spend, goalSpend: cost.GoalSpend
// through the Reconciler's cost.SpendCache, kept across passes, with Fresh cost.SpendFresh, so a
// running agent's spend lags by at most that); a goal whose spend can't be read
// gets a GoalFacts.SpendErr and never fails the pass.
//
// Goal directors (director.go): Observe gathers director.Facts for each active goal and each goal
// whose last tick isn't collected (directorFacts: the tick record joined with its terminal, the
// event log through director.FromLog, the measure history, the measure repo's default head through
// Git, live spend and the spend of sessions since the best measure through the cost cache, the
// goal's share, [director] quiet and gap); a goal whose facts can't be read is left out
// (State.DirectorErr) and waits as WaitGoalFacts, as does a tick of a goal whose spend can't be
// (GoalFacts.SpendErr). Decide's step 3c (planGoals, after review and before dispatch) adds
// director.PlanGoal's actions as Actions with Goal set and ID zero: GoalHold and GoalWarn always,
// Tick, CollectTick and Measure only with a Director hook (State.Directing). Tick starts an agent
// (mayStartAgent): a pause or the account hold keeps it back as a goal Wait of kind WaitPaused or
// WaitLimited, its debounce as WaitTick with Until; goal waits are Decision.Goals (Pass.Goals,
// Record.Goals), never Waiting. Run arms a timer to the earliest goal Until (nextGoalWake).
// executeGoal moves a held goal through goal.Transition (actor rotor), logs a warning on the goal's
// event key (goal.EventKey), and calls the Director for the rest, logging its detail there; a failed
// one backs the goal off (State.GoalBackoff).
//
// Ship (ship.go): with a ShipHook (ship.Hook), Observe gathers ship.Facts for each repo with
// [ship] on (the default branch's head, the record, the files changed since the last ship when
// the repo has when globs) and whether a build or delivery holds the project's lane (State.Ships,
// State.ShipLane). Decide's step 2c (planShips, pure) plans actions whose ID is zero and Repo and
// SHA set: ShipLost for a build or delivery that ended without a result (the lane free, no live
// ship terminal of the repo, ship.StartingFor after it started), ShipSkip from ship.Next's skip,
// and at most one Ship (ship.Next's build) or Deliver (ship.DeliveryDue) per pass, an untried
// delivery of a pinned build (Delivery.Requested) going before a branch build,
// none while one holds the lane or is starting. None starts an agent, so pause and the account
// hold never hold them. executeShip starts builds and deliveries in a ship terminal through the
// hook and returns: the pass never waits on one, and the record (written by internal/ship) carries
// its outcome to a later pass. It logs each start on the repo's key (ship.EventKey); a failed
// start backs the repo off (State.ShipBackoff).
//
// Previews (ship.go, after ship): with the ShipHook, Observe also gathers ship.PreviewFacts for each
// merging job of a repo with [preview] on and each job whose preview build or delivery is under way
// (State.Previews). planPreviews (pure, after planShips and only when ship left the lane free, so
// ship goes first) plans actions with the job's ID and SHA set: PreviewLost for a build or
// delivery that ended without a result (the lane free, no live previewer of the job,
// ship.StartingFor after it started), PreviewSkip from ship.NextPreview's skip, and at most one
// Preview (ship.NextPreview's build) or PreviewDeliver (a merging job's due delivery) per pass,
// shared with ship's one. executePreview starts them through ShipHook.StartPreview and returns; a
// failed start backs the job's previews off (State.ShipBackoff under previewBackoffKey). The
// merge watcher's gate (internal/merge) reads the record the build leaves.
//
// Stale (`rotor reap --stale`, stale.go) finds what rotor left behind, over every repo's worktrees:
// a non-active job's blocking leftovers (StaleJob, safety by Leftovers.Unsafe), review worktrees of
// an active job not in review (StaleReview), orphans (StaleOrphan: a worktree right under a repo's
// WorktreeDir whose name dispatch.NamedSerial reads and no job of that repo has; a job directory
// whose spec doesn't parse still counts as its job in every repo; unsafe with a live terminal
// labelled with its serial, when dirty, when its branch has commits or when git fails) and entries
// whose directory is gone (StaleMissing), a goal's measure worktree (dispatch.NamedGoal) while no
// live terminal measures that goal (StaleMeasure, hc.Terminal.Measures; unsafe without a core),
// then slot records whose worktree is gone (StaleSlot,
// always safe, freed by slot.Release). An active job's own worktree, a review worktree of a job in
// review, or a merging job's landing worktree is never an item, even with its directory gone.
// Whether a path git lists sits right under a repo's worktree_root is dispatch.UnderWorktreeDir.
// Removal is action.ReapStale only: prune first ((*dispatch.Dispatcher).PruneWorktrees), then
// action.Reap for a job, RemoveReviewWorktree for a review worktree and RemoveOrphanWorktree for an
// orphan; unsafe items only with force. The listing takes no lock and works without a core
// (StaleReport.NoTerminals); --yes takes the board lock. `rotor doctor` warns through
// doctor.CheckStale, fed by the Doctor.Stale finder cmd/rotor wires to Stale (doctor can't import
// this package).
package reconcile
