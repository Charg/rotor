// Package dispatch starts a worker on a job and reaps it again.
//
// Under merge_policy auto, a fresh DispatchJob first refuses when the default branch has no
// required status checks (doctor.AutoMergeSafe). DispatchJob cuts a branch and worktree, writes the
// worker's Claude Code settings, opens a tab in the project's app space (when there is an app),
// runs the project's setup commands in a fresh worktree, starts the worker in a core terminal,
// answers Claude Code's folder-trust prompt, sends the first prompt and moves the job to
// in-progress. Any failure undoes the steps before it and leaves the job ready. Reap removes the
// terminals, tabs, worktree and local branch.
//
// Code that works one job rebinds to the job's repo's config once it has found the job
// ((*Dispatcher).ForJob): dispatch, reap, grading, review and review worktrees all do. Agent
// prompts name the job's repo in a project of several repos (PromptRepo, the templates' .Repo).
//
// A job's branch is JobPlanFor's: the spec's recorded branch when set (a branch never changes once
// dispatched), else rotor/<NNNNN>[-<key>]-<slug> with the first safe tracker key. It is cut from
// <remote>/<default>, except under merge_policy = "local" without local_push, where local merges
// never reach the remote: then from the local refs/heads/<default>, after the usual fetch and
// fast-forward.
//
// A worker or grader command may carry {session} (config.SessionPlaceholder): each launch replaces
// it with a fresh UUID through ExpandSession, so launch code never passes Worker.Command or
// Grader.Command to the core unexpanded. The id goes in the worker or grader record (session) and
// in the start event's detail (", session <id>", SessionDetail). Code that needs an agent's session
// reads it from the record or, after reap, the event log. Resuming a recorded session (roles,
// shaping) goes through ResumeArgv (ErrNoResume when the transcript is gone).
//
// The project's setup and teardown commands run through internal/hook with HookEnv. Setup runs only
// when dispatch creates a fresh worktree (step setup); teardown runs before any removal of an
// existing job worktree once setup has started (the undo pushes it before running setup) or in
// reap, and its failure never keeps the worktree. Dispatch claims the worktree's slot first (step
// slot; see internal/slot) and puts ROTOR_SLOT (EnvSlot) in HookEnv; agents get it through SlotEnv.
//
// A retried job (failed → ready, reconcile.Retries) is resumed by ResumeJob (`rotor dispatch` of a
// retried job too): it closes every terminal of the job, live ones and graders, reviewers and the
// judge included (never Terminal.Shapes()), removes its review worktrees, keeps the branch and
// worktree (re-adding the worktree on the branch), moves the job ready → in-progress with a detail
// starting ResumeDetail, and gives the worker the retry note (PromptRetry, the prompt's .Retry:
// job.FailedFrom and the failure's detail, the spec's "## Comments", the review report's path when
// it failed at review) and the waiting feedback and answer, cleared only once delivered. A missing
// branch makes it a fresh dispatch. Redispatch (a dead worker of an in-progress job) is separate.
//
// A bricked worker (internal/limit) is replaced by ReplaceJob: same branch and worktree, fresh
// session, PromptRetry.Interrupted, detail ReplaceDetail, which counts as no redispatch.
//
// Reap keeps work: a branch with commits of its own (gitx.Git.Unmerged) of a job that isn't done is
// renamed to rotor/backup/<NNNNN> (BackupBranch, -<sha7> when that is taken, gitx.Git.RenameBranch)
// rather than deleted, and the reap's result and line name it (ReapResult.Backup). Only `rotor reap
// --delete-branch` deletes it (ReapOptions.DropBranch); --force only lets reap take an active job
// (Active) and still backs up, and the two combine. --stale takes no --delete-branch. The board's D
// on an active job sets only Active, so it backs up too. A done job's branch is deleted. Reap
// writes the job's cost digest (cost.Digest) before removing anything; a failure goes into
// ReapResult.Digest without stopping the reap.
//
// Reviewers and the judge each review in a worktree of their own, detached at the commit under
// review: <worktree_root>/<project>-<NNNNN>-review-<name> (-review-judge for the judge), or one
// shared <project>-<NNNNN>-review with [review] isolate = false (ReviewWorktree); the pre-push
// verify's is LandingWorktree (<project>-<NNNNN>-review-landing). Create and remove them only with
// (*Dispatcher).AddReviewWorktree (setup with HookEnv, ROTOR_WORKTREE the review worktree,
// ROTOR_BRANCH the job's branch; a failed setup removes it on app.Rollback; it claims a slot and
// fails with slot.ErrNone when none is free) and RemoveReviewWorktree (teardown first, never
// keeping it, then the slot is freed). Both are wrappers over AddDetached and RemoveDetached
// (detached.go), which make every detached worktree in a repo's config for an Owner: a job
// (JobOwner) or a goal (GoalOwner). A goal's measure worktree is MeasureWorktree
// (<worktree_root>/<project>-goal-<slug>-measure, which NamedGoal reads back and NamedSerial
// never does), detached at DefaultHead (the remote default branch's head, fetched first); its hooks
// see ROTOR_JOB and ROTOR_BRANCH empty, and its slot record names the goal (slot.Record.Goal). Find them among git's worktrees with ReviewWorktrees
// (symlink-safe); they count in a job's leftovers (Leftovers.Reviews, always safe) and reap removes
// them. The job's own worktree is never touched during review.
//
// git worktree list prints symlink-resolved paths, and a configured worktree may go through a
// symlink (macOS's /tmp): match a worktree against git's list with HasWorktree, never
// slices.Contains. Whether a path git lists sits right under a repo's worktree_root, and its
// spelling there, is UnderWorktreeDir; NamedSerial reads a serial from a worktree's name (<NNNNN>
// or <project>-<NNNNN>-review[-<name>]). PruneWorktrees and RemoveOrphanWorktree (teardown with
// HookEnv, ROTOR_JOB the name's serial, ROTOR_BRANCH its branch; the branch is kept) serve
// action.ReapStale.
//
// Messages to a live agent go through Tell(ctx, core, data, serial, terminal, text); only Tell and
// the first prompt type into terminals. Tell types into an idle (or done) agent through
// hc.SendWhenReady (Typed), writes to the job's inbox for a busy one (Queued) and reports Gone;
// queued counts as sent (feedback records are marked sent, answers cleared, the event's detail gets
// QueuedDetail), so a busy worker is never an error or a retry. Park a gone worker's text under
// state/ (answers/, feedback/) for the next worker's first prompt. A send-back (grading, review,
// merging) tells the worker through TellJob, which sends nothing while the job's goal is held
// (goal.Holding) and reports Parked: the caller parks the text as the job's waiting feedback
// (ticket.SaveFeedback, the event's detail gets ParkedDetail), and the reconciler's deliverParked
// tells it to the live worker once the goal is active again (a dead one's replacement gets it in its
// first prompt). Each pass the reconciler's
// deliverMail (before Plan, none while the account hold holds) types one pointer for an idle worker
// with pending mail (TellPending: delivered first, moved back to pending when busy, gone or failed)
// and logs reconcile.MailDetail. The other typists are the first prompts (dispatch, graders,
// reviewers), the reconciler's resume note and the escalation relay to mgmt, all through
// hc.SendWhenReady, whose terminal.send if accepts only idle or working (a done terminal needs a
// status check first). launch gives the worker its inbox ($ROTOR_INBOX, InboxHooks; see
// internal/inbox) and AgentEnv ($ROTOR_PROJECT, home.PassEnv).
//
// The worker prompt's steps live in prompts/: frame.md holds what every kind shares (steps 4-7,
// with the blocks conventions, verify and after a kind may override) and <kind>.md each kind's own,
// falling back to feature.md. Its goldens are in testdata (TestWorkerPromptGoldens); regenerate
// them with `go test ./internal/dispatch -update`. A test that sets its own terminal.run hook
// (env.onWorkerRun) must add the terminal to its tab and set the trust prompt itself, or the launch
// times out at "app never showed".
package dispatch
