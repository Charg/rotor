// Package slot hands out numbered slots to worktrees.
//
// A slot is an integer from the project's [slots] range (config.Slots) and nothing more: what it
// means (a port block, a database, a Compose project) is the project's business, through ROTOR_SLOT
// in its setup and teardown hooks and its agents' environment. A slot belongs to a worktree: it is
// claimed before the worktree's setup runs and released after its teardown. Each claim is a record,
// state/slots/<n>.json, created exclusively so two claimants can never hold one slot. The package
// imports only config and home: callers wire the busy probe (hook.Run).
//
// A zero range is off and nothing changes. A slot is claimed only through Take or Claim (the record
// Path: repo, worktree, and the job or, for a goal's measure worktree, the goal that owns it), freed only through Release, and found by worktree with Find or Of
// (symlink-safe, config.SamePath). Free is the lowest slot neither claimed nor busy; a probe error
// counts as busy. The real probe is dispatch.SlotBusy: busy through hook.Run with ROTOR_SLOT and
// dispatch.SlotBusyTimeout; exit 0 is busy.
//
// Dispatch claims a fresh job worktree's slot (step slot, before the worktree and setup; a worktree
// that already holds one keeps it) and its undo frees it after teardown; reap and
// RemoveOrphanWorktree free it once the worktree is removed. dispatch.Plan.Slot puts ROTOR_SLOT
// (dispatch.EnvSlot) in the hook environment (teardown looks the slot up when the plan has none);
// an agent working in a worktree gets it through dispatch.SlotEnv (the worker in launch, graders in
// grade, reviewers and the judge in review).
//
// The reconciler's Observe gathers State.Slots (SlotFacts: records plus the probe, counted only up
// to the ready jobs that need one plus one, a job whose worktree holds one needing none; nothing is
// probed while no dispatch can start), and Decide holds a dispatch with no free slot as WaitSlots.
// A job worktree keeps its slot until reap, so a job that will be code reviewed dispatches only
// while a slot stays free beside it for its review worktrees (unit.reviewed); otherwise jobs in
// review could hold every slot and wait for good.
//
// A new detached worktree (dispatch's AddDetached: review, landing, a goal's measure) claims one
// before `worktree add` and fails with ErrNone when none is free; RemoveDetached (for a job's,
// through RemoveReviewWorktree) frees it after teardown. On ErrNone
// review.Stage starts nothing for that agent and keeps the wait on its record (internal/review).
// The board shows the wait on the card's review state and in the expanded pane ((*Model).slotWait).
// `rotor doctor` reports slots once per project (doctor.CheckSlots: the range, each slot in use, a
// Warn for the orphaned records reconcile.Stale names, Stale.OrphanSlots, which CheckStale leaves
// out, and for one slot while code review is on).
package slot
