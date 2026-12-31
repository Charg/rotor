// Package doctor implements `rotor doctor`: read-only checks that a project can run, each reported
// as pass, warn or fail with a hint on how to fix it.
//
// In a project of several repos, doctor checks each repo under a heading (Result.Repo) and warns
// for each config.Project.Ignored. It reports an unmigrated checkout and a data directory claimed
// by another checkout, and claims nothing.
//
// The gh check is RepoHost (`gh repo view --json url`, the only way to find a repo's host), never a
// bare `gh auth status`, which fails for a problem on any host gh knows. Every `gh api` call in
// rotor passes --hostname with that host or a PR URL's.
//
// Whether the project's verify commands will run is CheckVerify (its program on PATH after
// unwrapping `nix develop -c`, a `just <recipe>`'s recipe in `just --summary`). doctor reports it
// and `rotor init` prints it; both take the recipe lister as a dependency (RecipeLister, the real
// one JustRecipes) so tests use a fake. Change the check here, not in either caller. CheckSetup and
// CheckTeardown check the setup and teardown commands with the same per-command check
// (checkCommands), except that none configured passes. That check and CheckGraderIndependence find
// a command's program with unwrap (skips VAR=value words, unwraps `nix develop -c`); use it rather
// than parsing commands again. Grader independence is advice: the same agent and --model for worker
// and grader is a Warn, never a Fail; CheckJudgeIndependence is the same advice for the judge
// (through the shared independence). CheckReview reports code review: off when disabled, else every
// enabled reviewer's and the judge's command through checkCommands (the resolved cfg.Reviewers()
// and cfg.JudgeCommand()), listing each reviewer as blocking or advisory, with its when globs.
//
// The version checks ("rotor version", "gh version", "agent CLI <program>", and the version parts
// of "core version" and "herdr app", versions.go) look each tool's latest release up only through
// Releases (Fetcher: GitHub through gh with an explicit --repo github.com/..., herdr's manifests
// and npm dist-tags over HTTP with a rotor/<version> User-Agent and nothing else identifying;
// LatestAll under one LookupTimeout) wrapped in Cache (CachePath, host-wide
// $XDG_CACHE_HOME/rotor/releases.json, CacheTTL; modes Normal, Refresh and Offline from
// ResolveMode, which ROTOR_NO_UPDATE_CHECK=1 forces offline). Versions are read with ParseVersion
// and compared by Judge. Being behind is a Warn, never a Fail; a failed lookup leaves the level as
// it is with a note. The fix follows how the tool was installed (its symlink-resolved path:
// /nix/store/ is nix, and for rotor $GOBIN, $GOPATH/bin or ~/go/bin is go install). Anything that
// only reads the cache (the board, CachedRotor) never fetches.
//
// CheckSlots reports slots once per project (internal/slot). CheckStale warns about what
// reconcile.Stale finds, through the Doctor.Stale finder cmd/rotor wires (doctor can't import
// reconcile). CheckGoalShares reports how max_workers splits between running goals and ad-hoc
// jobs (goal.Weights, goal.Shares, the same split the reconciler uses) and warns for a goal whose
// share rounds to 0. CheckSkills reports the installed skills for the primary repo only (skills.Check).
// CheckMod reports the herdr-app mod in the app's folder (mod.Check), once per computer and outside a
// repository too: only an installed copy that differs warns.
package doctor
