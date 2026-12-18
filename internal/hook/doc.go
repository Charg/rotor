// Package hook runs a project's worktree setup and teardown commands (config.Setup,
// config.Teardown): each through sh -c, in order, stopping at the first failure.
//
// They run only through Run, with Timeout per command and dispatch.HookEnv (ROTOR_ROOT, ROTOR_JOB,
// ROTOR_WORKTREE, ROTOR_BRANCH, and ROTOR_SLOT when the worktree holds a slot). When each runs is
// internal/dispatch's business. Run also runs a slot's busy probe (dispatch.SlotBusy). Output
// (OutputTo, copying to a writer as it goes) is Run for one command whose stdout the caller reads,
// success or not: a goal's measure (internal/director).
package hook
