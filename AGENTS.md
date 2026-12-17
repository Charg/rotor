# AGENTS.md

<!-- BEGIN TEMPLATE: managed by Charg/template through `copier update`. Edit it there, not here. -->

## Toolchain

- **The toolchain is the nix flake.** Run everything inside `nix develop` (direnv loads it through
  `.envrc`), or one-shot as `nix develop -c just <recipe>`. Never install tools ad hoc or pin a tool
  version in a script or workflow: add it to `flake.nix`, bump it with `nix flake update`.
- **`just` is the only interface.** Recipes are one-line shims over scripts in `hack/`, and CI calls
  the same recipes a developer runs locally. New behaviour goes in `hack/`, then gets a recipe, then
  CI calls the recipe. No logic in workflow YAML beyond setup and secrets.
- **`hack/` scripts** are bash and start with `source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"`,
  which sets `set -euo pipefail` and holds the shared helpers (`log`, `die`, `require_tools`,
  `repo_files`).
- Run `just lint` before committing. The prek hook (`just install-hooks`) runs it on commit.
- Plans, tickets and throwaway output go in `.scratch/` (gitignored).

## GitHub Actions

- Workflows start with `permissions: {}` and grant each job only what it needs. Check out with
  `persist-credentials: false`.
- Pin every `uses:` to a full commit SHA with a version comment.
- After adding or bumping an action, regenerate `.github/workflows/actions.lock` with
  `gh actions-lock --no-narrow`. Without `--no-narrow` it rewrites SHA pins to tags, which zizmor's
  `unpinned-uses` audit rejects.
- Renovate policy (release age, automerge, nix lock maintenance) comes from the shared preset in
  `Charg/template` (`renovate/default.json5`). `.github/renovate.json5` holds only this repo's
  additions.

## Commits

- Conventional commits: `feat:`, `fix:`, `chore:`, `ci:`, `docs:`, `refactor:`, `test:`,
  optionally scoped (`feat(api): ...`).
- Work on a branch and open a PR. PRs squash-merge. Don't commit to `main` directly.
- Commit only when asked.

## Go

- Go and golangci-lint come from the flake. `just lint` runs golangci-lint's linters and formatters
  (`.golangci.yml`) over every module (`hack/lint.d/go.sh`); `just fmt` applies the formatters and
  `just test` runs `go test ./...`.
- The flake's Go is the one golangci-lint is built with (it can be newer than `pkgs.go`).
  `go.mod`'s `go` line must not be newer than it, or golangci-lint refuses the module.
- The shell has no C compiler and sets `CGO_ENABLED=0`. A project that needs cgo adds `pkgs.gcc`
  to `flake.nix` and drops that line.
- Renovate groups Go module patches (automerged) and minors (manual); `k8s.io` and `sigs.k8s.io`
  modules move together in one manual group, and the Go toolchain bump is its own manual PR.
- After changing `go.mod` or `go.sum`, run `just vendor-hash`: the nix package's `vendorHash`
  goes stale and CI's `nix-build` job fails. Renovate PRs get it from two workflows with no stored
  token: `vendor-hash-check` (read-only, `just vendor-hash --print`) uploads the new hash, and
  `vendor-hash-fix` (`workflow_run`, the default branch's copy) validates it, commits it through
  the contents API with `GITHUB_TOKEN` (`just vendor-hash-apply`) and starts `ci.yaml` on the
  branch.

## Template

- Shared files (flake, justfile, `hack/tools.sh`, `hack/lint.sh`, `hack/lint.d/`, lint configs, CI,
  this section) come from `Charg/template`; the answers are in `.copier-answers.yml`, which is
  never edited by hand. Pull template changes with `copier update` and resolve any conflicts it
  leaves. Add a flavour with `copier update --data 'flavours=[...]'`, listing every flavour wanted.
- Projects extend the shared files freely (packages in `flake.nix`, recipes, lint steps; a new lint
  step can be its own script in `hack/lint.d/`);
  `copier update` merges template changes around those edits.
- Only the text between the TEMPLATE markers in this file belongs to the template. Project rules go
  under `## Project` below.

<!-- END TEMPLATE -->

## Project

Ticket board and dispatcher for coding agents running in herdr. One Go binary: a Bubble Tea board
TUI plus a CLI that runs a project's jobs through agents in herdr terminals and git worktrees.
Design: `$ROTOR_JOBS/rotor-00001/spec.md`, and `$ROTOR_JOBS/feature-dispatch-00003/spec.md` for jobs.

Jobs, their tickets and plans for them live in `$ROTOR_JOBS`, the `jobs/` of rotor's data
directory, outside the repository: never in `.scratch/`. The template's `.scratch/` line under
Toolchain covers only throwaway output, and rotor ignores anything there that isn't a
`<slug>-<NNNNN>/` job directory.

A job (`spec.md`) is the unit of work: one worktree, branch, worker and PR, with the full
lifecycle (its playbook's rules, `job.RulesFor`): graded, then code reviewed (`review`, when its
playbook is `Reviewed`), then merged. Its tickets are a checklist with status
`draft`, `ready` or `done` (`ticket.Rules`); the worker makes one commit per ticket with a
`Rotor-Ticket: <NNNNN>/<NN>` trailer. A job's `kind` chooses its playbook
(`job.PlaybookFor`): a `bug` is reproduced with a failing test first, may have no tickets (then
its commits carry the bare serial, `Rotor-Ticket: <NNNNN>`) and is graded as a whole; a `chore` may
also have no tickets and is graded by `rotor grade verify` alone, with no grader agent. A job's
touches (`(*Job).Touches()`) are its tickets' touches; a ticketless bug or chore declares them
in its spec's `touches` instead, and readying refuses a job with both, and a ticketless chore
with neither (`Playbook.NeedsTouches`). A `spike` is a question to answer, not a change to make:
its spec needs a `## Questions` section and it has no tickets; its worker writes a report (the result file) and raises follow-ups as concerns, and its
commits are prototypes that never merge. A grader judges the report as a whole, and a satisfied
spike goes straight to done with no merging stage and no PR: rotor keeps the result as `report.md` in the
spike's directory (`job.KeepReport`) and the files its branch changed, at the branch tip, under
`prototypes/<repo path>` beside it (`job.PrototypesPath`, `job.KeepPrototypes`), and the reaper
deletes its worktree and branch. Concerns cite a prototype by its kept path, never the branch. The concern
inbox is a standing `kind: inbox` job that is never dispatched. No code path dispatches, grades
or reviews a single ticket.

A new reconciler-wide invariant goes in both `### Conventions` below and the `checks` of the
`rotor-invariants` reviewer in `rotor.toml`, so code review checks every change against it.

### How to verify

Workers and graders check against these:

```sh
just lint   # golangci-lint linters + formatters, plus the template's linters
just test   # go test ./...
```

### Conventions

- A project's jobs and rotor's state live outside the repository, in its data directory
  (`Config.Data`, `home.Project`: `$XDG_DATA_HOME/rotor/projects/<project>/`, else
  `~/.local/share/rotor/projects/<project>/`, `<project>` being `$ROTOR_PROJECT` or the config's
  `project`): `jobs/` (`home.Jobs`) and `state/` (`home.State`). State and tracker paths are
  built from `Config.Data`, never `Config.Root`; `Config.Root` is the main checkout, for git,
  worktrees and the repo's own files. A function that needs only state takes the data directory
  (`data`); one that needs both takes both. In this file `state/...` and `jobs/...` are relative
  to the data directory.
- A project is `config.Project` (`config.LoadProject`): its repos (`[[repo]]` in
  `$XDG_CONFIG_HOME/rotor/projects/<project>/project.toml`, `config.ProjectPath`; the first is
  the primary) and the whole-project settings (`config.ProjectKeys`: `project`, `max_workers`,
  `stall_after`, `usage_limit_backoff`, `throttle_backoff`, `[mgmt]`, `[planner]`,
  `[tracker]`, `[slots]`), which come from project.toml when there is one and
  are copied into every repo's `Config`. Every other key is per repo, from that repo's own
  `rotor.toml`. Without a project.toml a project is the one checkout it is run in, as before. A
  `Config` knows its project (`ProjectOf`); `ForRepo(name)` is the config of a job's repo
  (`""` the primary). Compare checkout paths with `config.SamePath` (symlink-safe). A project
  with a project.toml never claims its data directory (`checkHome`).
- Code that works one job takes the job's repo's config, never the primary's or whichever repo
  the command ran in: `(*dispatch.Dispatcher).ForJob(f)` (dispatch, reap, grading, review and
  review worktrees rebind to it once they have found the job; merging's `subject` carries the
  job's repo config, which `WatchMerge` and the local merge work with, so pushes, PRs, `gh`
  calls and `RepoHost` go to that repo), `cfg.ForRepo(f.Repo)` elsewhere,
  `repoConfig` in `internal/reconcile`. Project-wide things (the data directory, the worker
  pool, the event log, terminals' project label) stay per project; the reconciler lists every
  repo's worktrees (`projectWorktrees`). Agent prompts name the job's repo in a project of
  several repos (`dispatch.PromptRepo`, the templates' `.Repo`).
- In a project of several repos, doctor checks each repo under a heading (`Result.Repo`) and warns
  for each `Project.Ignored()`; init starts the roles in the primary repo whichever repo it runs
  in, lists the other repos in `additionalDirectories` and writes a repo's `rotor.toml` without
  `project`. The board names a job's repo on its card and takes per-job limits (`max_attempts`,
  `max_review_rounds`, reviewers) from the job's repo (`(*Model).repoConfig`).
- Commands open a project through `app.open` (`cmd/rotor/main.go`), which refuses a main
  checkout still holding a job directory (`<slug>-<NNNNN>/` with a file) in `.scratch/` or any
  file in `.rotor/` (`home.CheckMigrated`; `rotor migrate`, `home.Migrate`, moves them). Other
  files in `.scratch/` aren't rotor's: they never make a checkout unmigrated and migrate leaves
  them and claims the data directory for the checkout (`home.Claim`, its
  `checkout` file), failing for a second checkout of the same project; a checkout whose recorded
  path is gone (moved, renamed) is taken over. Only `rotor migrate` and
  `rotor doctor` load the config unchecked (`app.load`); doctor reports both conditions and
  claims nothing. `rotor init` runs `checkHome` itself before setup (setup may write
  `rotor.toml`, so it can't open the project first). The old directory names are `home.LegacyJobs` / `home.LegacyState`, never
  string literals.
- Every terminal rotor starts gets `$ROTOR_PROJECT` when rotor has it (`home.PassEnv`, through
  `dispatch.AgentEnv` for agents): the core starts terminals with its own environment. mgmt and
  the planner also get `$ROTOR_JOBS` (`home.JobsEnv`), and init lists the data directory in
  `.claude/settings.local.json`'s `permissions.additionalDirectories` so they can work on the
  jobs; skills name `$ROTOR_JOBS`, never a path.
- Talk to herdr-core through `internal/hc` (its socket API), never by shelling out to `hc`: the
  CLI starts a core when none is running, rotor must not.
- The account hold is `internal/limit` (`state/limited`, `limit.State`): when an agent's turn ends on
  an API refusal that says the shared Claude account can't take requests (`cost.Refusal`, classified
  by the one ordered list `cost.RefusalKinds`, pinned by `internal/cost/testdata/refusal-*.jsonl`),
  rotor starts no agent until it lifts. An idle agent's turn is read only through `limit.Check`:
  once per terminal and turn (`state/limit-turns.json`, `limit.TurnsFile`), from the session in
  the agent's record, raising the hold (`limit.Raise`) for `limit`, `throttle` and `auth`. The
  reconciler checks every idle agent terminal at the start of a pass (`watchTurns`, before
  `Plan`); grading and review apply its one rule for an idle judging agent with no output,
  `limit.Interrupted`, before counting it unusable, and leave a refused one as it is (no verdict, round
  file or retry; its terminal stays open). While `State.Holds(now)`, `Decide` holds every
  agent-starting action as `WaitLimited` beside `WaitPaused`, a pass skips one a hold raised
  mid-pass (`heldSince`), and grading and review start no agent themselves (`limit.Held`). A
  limit hold lifts `usage_limit_backoff` and a throttle hold `throttle_backoff` after rotor saw
  the refusal (`limit.BackoffFor`); an auth hold only through `rotor resume` (`action.Resume`,
  which lowers pause and hold, `limit.Clear`, and resets `State.Escalated`). `rotor limit` prints
  it; the board shows a LIMITED band. A raise whose detail ends in "; mgmt told" (a limit of a
  `rateLimitType` not in `Escalated`, or a new auth hold; `limit.ParseEscalation`) becomes a
  `rotor: limited` escalation, dropped while pending once the hold ends (`limit.Ended`).
  Throttling never escalates. An agent with no session in its record (no `{session}` in its
  command) can't be checked.
- Once the hold no longer holds (past `Lifts`, or cleared), the reconciler's `resumeAgents` (start of
  a pass, before `watchTurns`) sends each live, idle interrupted agent `limit.ResumeNote` through
  `hc.SendWhenReady`, marking it `Agent.Sending` first (`limit.MarkSending`; a marked one is never
  sent again), forgets gone ones (`limit.Gone`), moves the told ones to `State.Resumed`
  (`limit.Resumed`, with the turn the note went in at) and then lowers the hold (`limit.Lower`,
  `LoweredPrefix`). `limit.Check` watches a resumed agent's next idle turn: a hold refusal raises
  the hold again, a `poisoned` one marks it `WatchBricked`, anything else ends the watch. A
  bricked worker is replaced by the plan's `Replace` action (its `Replaces` the old terminal; `(*dispatch.Dispatcher).ReplaceJob`:
  same branch and worktree, fresh session, `PromptRetry.Interrupted`, detail `ReplaceDetail`, which
  counts as no redispatch); a bricked grader, reviewer or judge is relaunched by its step for the
  same round with the same retries when `limit.Interrupted` says `bricked` (`Grader.replace`, `Stage.replace`; a replacement's note keeps a start note's form so `cost.Refs` counts its session). Every replacement goes
  through `limit.Replaced`, and a replacement that is poisoned too is `WatchGaveUp`: left as it is,
  logged with `limit.BrickedAgainDetail` on the job, which `escalate` turns into
  `rotor: limited poisoned <NNNNN>`.
- Every `gh api` call passes `--hostname`: `gh api` goes to github.com otherwise and, unlike
  `gh pr` / `gh run`, doesn't infer the host from the repository, so a GitHub Enterprise Server
  project breaks. Use the repo's host from `doctor.RepoHost` (`gh repo view --json url`, the
  only way to find it) or a PR URL's host (`merge.splitPR`). doctor's `gh` check is
  `RepoHost`, never a bare `gh auth status` (which fails for a problem on any host gh knows).
- Talk to the desktop app through `internal/app` (the `herdr-app` CLI). The app is optional:
  treat `app.ErrUnavailable` as headless, not as a failure.
- Job state changes only through `internal/job` transitions and ticket state only through
  `internal/ticket` transitions; never edit frontmatter ad hoc.
- A job's tracker refs (spec `refs` and `closes`, `(*Job).Refs` / `Closes`, in that order as
  `(*Job).TrackerRefs`) are only references to external issues (Jira, Linear): rotor never calls
  a tracker's API, holds no tracker credentials and syncs nothing. A ref is a key or an http(s)
  URL (`job.IsRefURL`); the whole-project `[tracker]` (`config.Tracker`, `cfg.Tracker`: `key`
  pattern, `url` with `{key}`) says what a key looks like. Readying checks them with
  `job.CheckRefs(f, cfg.Tracker.Key)` (through `action.ReadyJob`'s `tracker`), and a ref
  becomes a URL only through `job.RefURL(ref, cfg.Tracker.URL)`. A job's branch is
  `dispatch.JobPlanFor`'s: the spec's recorded `branch` when set (a branch never changes once
  dispatched), else `rotor/<NNNNN>[-<key>]-<slug>` with the first safe tracker key; the PR body's
  `## Tracker` section is `merge.TrackerSection`. Tracker keys never go in the PR title. Listing
  and opening a job's refs (`rotor job refs [--open]`, board key `t`) go through `action.Refs` /
  `action.OpenRefs`.
- A job's lifecycle runs `in-progress → grading → review → merging → done`. `review`
  (`ticket.Review`) is the code review stage: a satisfied grade moves a job whose playbook is
  `Reviewed` (feature, bug, chore; never a spike) there while `[review] enabled`, else straight
  to `merging` (`Playbook.Satisfied(review)`); it runs in `internal/review`. The PR /
  local-accept stage is the status `merging` (`ticket.Merging`), run in `internal/merge` (PRs,
  local merges, checks, stalls; the reconciler's `MergeWatcher`, action `WatchMerge`). Event-log
  entries written before 00055 named the PR stage `review`; since the code review stage took the
  name they read as review, so match statuses on the raw string. A ticket file in `review` is a
  legacy ticket (`ticket.LegacyStatuses`).
- Keep external effects (core, app, git, gh) behind interfaces so commands and the reconciler are
  testable with fakes.
- Behaviour that differs by kind comes from the job's playbook (`job.PlaybookFor`,
  `(*Job).Playbook()`, `job.Check(kind, ...)`); find the concern inbox with
  `job.IsInbox`. Code outside `internal/job` never compares `f.Kind`.
- Adding a kind: register its playbook in `internal/job/kind.go`, add a worker prompt section
  `internal/dispatch/prompts/<kind>.md` (it falls back to `feature.md`), and, if it is graded as a
  whole by an agent, an entry in `grade.unitPrompts`. Loops over what a job's graders judge go
  through `grade.Subjects(f)`, so a new grading mode changes only `Subjects`. Ask the grading mode
  `WholeUnit()` / `Agent()` rather than comparing it to `GradeVerify` or `GradeWholeUnit`.
- A resubmitted per-ticket job regrades only the tickets `grade.Regrade` picks: a ticket whose
  last verdict was satisfied (`grade.Kept`, `state/graded/<NNNNN>-<NN>.json`, saved with the
  HEAD it was graded at) keeps it when no commit since carries its trailer and no file the
  worker changed since (the branch's own commits, and only hand-resolved files of its merges)
  matches its touches or its own commits' files. When any ticket is kept, the round first runs
  the verify gate (`Grader.gate`: the verify-only grader under the job's own grader record); a
  failure sends the job back with no agent grader. A kept ticket has a done grader record for
  the round marked `Kept`, so it counts as graded; the job itself is the first of
  `grade.Subjects` for a per-ticket job (its gate, done with no terminal when the round needs
  none), and a busy grader judging the job itself holds the whole grading step.
- A job back in review keeps its last approval, with no reviewer or judge, when that report was
  `approved` at a commit X that is an ancestor of the branch's head and every commit since on its
  first-parent line is a merge of commits already in the base with no hand-resolved file
  (`grade.WorkerChanges`, the regrade's own helper; no own commit, even an empty one). Rotor
  writes the round's report with `kept` naming X and logs "approval kept from <X>"
  (`review.Stage`'s `keep`). A `changes_requested` report never carries over.
- Every grading round's verdict is kept in `state/rounds/` (`grade.RoundVerdictPath`:
  `<NNNNN>-<NN>.r<round>.json` for a ticket, `<NNNNN>.r<round>.json` for the job itself, a
  whole-unit grader or verify gate), written by `recordVerdict` when `stepGrader` collects it
  (an unusable round's file holds the synthesized `failed` verdict; a kept ticket gets none) and
  only when its content changes. The live `state/verdicts/` file is removed at the next launch;
  the round files never are, reap included. Code that measures grader quality reads past
  verdicts there, never from agent transcripts.
- Import cycles: `reconcile` imports `grade`, `dispatch` and (through `dispatch`) `doctor`, and
  `review` imports `dispatch`. So `grade` and `doctor` can't use reconcile's helpers, and
  `dispatch` can't use `review`'s (e.g. the report path): compute the input where both are
  importable (`cmd/rotor`, `reconcile.Live`) and pass it in, as a value or a function field. The
  touches globs (`touches.Match`, `touches.Outside`, `touches.Overlap`) live in the leaf package
  `internal/touches`, which imports no rotor package, so any package may use them.
- Jobs are the unit of work. In `reconcile`, `merge`, `grade`, `action` and the
  answer/feedback files a job is `ticket.JobID(serial)` (Number 0, printed as the bare
  serial); those paths reject ticket IDs (`id.IsJob()`).
- Graders carry `hc.LabelGrades` (the ticket they judge, or the bare serial for a whole-unit
  grader or a verify gate, which is also its `$ROTOR_GRADING`) and `hc.LabelJob`; workers carry only
  `hc.LabelJob`. Find terminals by these labels, not by name: a job's through `Terminal.Job()` or
  `hc.ListJob`. Workers get `$ROTOR_JOB`, the job's serial, which is all the CLI reads to know
  it runs as a job's worker. A whole-unit grader's (or verify gate's) record is
  `state/graders/<NNNNN>-unit.json` (`grade.GraderRecordPath`); `<NNNNN>.json` is the feedback
  record (`grade.LoadRecord`).
- A worker or grader command may carry `{session}` (`config.SessionPlaceholder`): each launch
  replaces it with a fresh UUID through `dispatch.ExpandSession`, so launch code never passes
  `Worker.Command` or `Grader.Command` to the core unexpanded. The id goes in the worker or grader
  record (`session`) and in the start event's detail (`, session <id>`, `dispatch.SessionDetail`).
  Code that needs an agent's session reads it from the record or, after reap, the event log.
- Reap keeps work: a branch with commits of its own (`gitx.Git.Unmerged`) of a job that isn't done
  is renamed to `rotor/backup/<NNNNN>` (`dispatch.BackupBranch`, `-<sha7>` when that is taken,
  `gitx.Git.RenameBranch`) rather than deleted, and the reap's result and line name it
  (`ReapResult.Backup`). Only `rotor reap --delete-branch` deletes it
  (`dispatch.ReapOptions.DropBranch`); `--force` only lets reap take an active job (`Active`) and
  still backs up, and the two combine. `--stale` takes no `--delete-branch`. The board's `D` on an
  active job sets only `Active`, so it backs up too. A done job's branch is
  deleted as before.
- Reap writes a job's cost digest, `state/costs/<NNNNN>.json` (`cost.DigestPath`, `cost.Digest`),
  before removing anything: the job's serial, slug, kind and ticket count; each worker and grader
  session the event log's start events record (`cost.Refs`: id, role (`worker`, `grader`,
  `reviewer`, `judge`), the ticket or `unit` a grader judged or the reviewer's name, round) with its transcript totals (`cost.Summarize`), or `missing` when Claude
  Code's transcript is gone; and totals by role (`totals.roles`) and overall (`totals.all`), in
  tokens and dollars by token type. Missing sessions count in no total. It is rewritten only when
  its content changes (`cost.Write`), a job whose log records no session gets none, and a failure
  goes into the reap's detail (`ReapResult.Digest`) without stopping the reap. Read transcripts
  only through `internal/cost` (`cost.Find` honours `$CLAUDE_CONFIG_DIR`); prices are
  `cost.Prices`, and a model not in it counts tokens and no dollars. `rotor stats` sums the
  digests (`cost.Load`, `cost.Sum`), with review (reviewers and judge) as its own column. A new
  agent role's start note must match a `cost.Refs` pattern, or its cost goes uncounted.
- Whether the project's `verify` commands will run is `doctor.CheckVerify` (its program on PATH
  after unwrapping `nix develop -c`, a `just <recipe>`'s recipe in `just --summary`). `rotor
  doctor` reports it and `rotor init` prints it; both take the recipe lister as a dependency
  (`doctor.RecipeLister`, real one `doctor.JustRecipes`) so tests use a fake. Change the check
  there, not in either caller. `doctor.CheckSetup` and `doctor.CheckTeardown` check the
  `setup` and `teardown` commands with the same per-command check (`checkCommands`), except
  that none configured passes. That check and `doctor.CheckGraderIndependence` find a command's
  program with `unwrap` (skips `VAR=value` words, unwraps `nix develop -c`); use it rather than
  parsing commands again. Grader independence is advice: same agent and `--model` for worker and
  grader is a `Warn`, never a `Fail`; `doctor.CheckJudgeIndependence` is the same advice for the
  judge (through the shared `independence`). `doctor.CheckReview` reports code review: off when
  disabled, else every enabled reviewer's and the judge's command through `checkCommands` (the
  resolved `cfg.Reviewers()` / `cfg.JudgeCommand()`), listing each reviewer as blocking or
  advisory.
- doctor's version checks ("rotor version", "gh version", "agent CLI <program>", and the version
  parts of "core version" and "herdr app", `internal/doctor/versions.go`) look each tool's latest
  release up only through `doctor.Releases` (`Fetcher`: GitHub through gh with an explicit
  `--repo github.com/...`, herdr's manifests and npm dist-tags over HTTP with a `rotor/<version>`
  User-Agent and nothing else identifying; `LatestAll` under one `LookupTimeout`) wrapped in
  `doctor.Cache` (`CachePath`, host-wide `$XDG_CACHE_HOME/rotor/releases.json`, `CacheTTL`; modes
  `Normal`, `Refresh`, `Offline` from `ResolveMode`, which `ROTOR_NO_UPDATE_CHECK=1` forces
  offline). Versions are read with `doctor.ParseVersion` and compared by `doctor.Judge`. Being
  behind is a `Warn`, never a `Fail`; a failed lookup leaves the level as it is with a note. The fix
  follows how the tool was installed (its symlink-resolved path: `/nix/store/` is nix, and for rotor
  `$GOBIN`, `$GOPATH/bin` or `~/go/bin` is go install). Anything that only reads the cache (the
  board, `doctor.CachedRotor`) never fetches.
- A project's worktree `setup` and `teardown` commands run only through `internal/hook`
  (`hook.Run`: in order through `sh -c`, first failure wins, `hook.Timeout` per command) with
  `dispatch.HookEnv` (`ROTOR_ROOT`, `ROTOR_JOB`, `ROTOR_WORKTREE`, `ROTOR_BRANCH`). Setup runs
  only when dispatch creates a fresh worktree (step `setup`); teardown runs before any removal
  of an existing job worktree once setup has started (dispatch's undo pushes it before running
  setup) or in reap, and its failure never keeps the worktree.
- A worktree's slot is `internal/slot`: an integer from the whole-project `[slots]` range
  (`config.Slots`, `min`..`max`, optional `busy` probe command; zero is off and nothing
  changes). A slot is claimed only through `slot.Take` / `slot.Claim` (the record
  `state/slots/<n>.json`, `slot.Path`, created exclusively: repo, worktree, job), freed only
  through `slot.Release`, and found by worktree with `slot.Find` / `slot.Of` (symlink-safe).
  `slot.Free` is the lowest slot neither claimed nor busy; a probe error counts as busy. The
  package imports only `config` (`config.SamePath`) and `home`: callers wire the busy probe
  (`dispatch.SlotBusy`: `busy` through `hook.Run` with `ROTOR_SLOT`, `dispatch.SlotBusyTimeout`;
  exit 0 is busy). Dispatch claims a fresh job worktree's slot (step `slot`, before the worktree
  and setup; a worktree that already holds one keeps it) and its undo frees it after teardown;
  reap and `RemoveOrphanWorktree` free it once the worktree is removed. `Plan.Slot` puts
  `ROTOR_SLOT` (`dispatch.EnvSlot`) in `HookEnv` (teardown looks the slot up when the plan has
  none); an agent working in a worktree gets it through `dispatch.SlotEnv` (the worker in
  `launch`, graders in `grade`). `Observe` gathers `State.Slots` (`SlotFacts`: records plus the
  probe, counted only up to the ready jobs that need one plus one, a job whose worktree holds one
  needing none; nothing is probed while no dispatch can start), and `Decide` holds a dispatch
  with no free slot as `WaitSlots`. A job worktree keeps its slot until reap, so a job that will
  be code reviewed dispatches only while a slot stays free beside it for its review worktrees
  (`unit.reviewed`); otherwise jobs in review could hold every slot and wait for good. A new review worktree
  (`AddReviewWorktree`) claims one before `worktree add` and fails with `slot.ErrNone` when none
  is free; `RemoveReviewWorktree` frees it after teardown. On `slot.ErrNone` `review.Stage`
  starts nothing for that agent and keeps the wait on its record (`Record.Waiting`, no `State`,
  its round's retries, problem and the bricked agent it replaces kept, `Record.next`,
  `Record.Replaces`, so the deferred start still goes through `limit.Replaced` in
  `(*Stage).begin`; written and logged only when new): not a
  failure, no retry; reviewers and the judge get `ROTOR_SLOT` through `dispatch.SlotEnv`. The
  board shows the wait on the card's review state and in the expanded pane (`(*Model).slotWait`).
  `rotor doctor` reports slots once per project (`doctor.CheckSlots`: the range, each slot in use,
  a `Warn` for the orphaned records `reconcile.Stale` names, `Stale.OrphanSlots`, which
  `CheckStale` leaves out, and for one slot while code review is on).
- A ready job goes back to draft only through `action.ParkJob` (`rotor job park <NNNNN>`, board
  key `P`), and only before its first dispatch (`job.Dispatched`: no `ready → in-progress` event
  for it); a person only. It moves the job `ready → draft` with its ready tickets in one
  `job.Transition` (`From: ready`), so a parked job is exactly a draft: readying it again is no
  retry and raises no escalation. A dispatched job is failed instead, never parked.
- A retry resumes. Any `failed → ready` move is a retry (`rotor job retry`, `rotor job ready`,
  board key `R`): the reconciler reads it from the event log (`reconcile.Retries`, `State.Retries`,
  beside `Redispatches`) and plans a `Dispatch` with `Resume` set, so the retried job's own
  terminals, worktree, review worktrees and commits never hold it (`WaitLeftover`); with its branch
  gone its leftovers hold it as any job's, and overlap, `max_workers`, pause and backoff hold it as
  ever. The resume is `(*dispatch.Dispatcher).ResumeJob` (`rotor dispatch` of a retried job too):
  it closes every terminal of the job, live ones and graders, reviewers and the judge included
  (never `Terminal.Shapes()`), removes its review worktrees, keeps the branch and worktree
  (re-adding the worktree on the branch), moves the job `ready → in-progress` with a detail
  starting `dispatch.ResumeDetail`, and gives the worker the retry note (`dispatch.PromptRetry`,
  the prompt's `.Retry`: `job.FailedFrom` and the failure's detail, the spec's `## Comments`,
  the review report's path when it failed at review) and the waiting feedback and answer, cleared
  only once delivered. A missing branch makes it a fresh dispatch. `rotor job retry --fresh`
  (`action.RetryFresh`) reaps the job first (backing its branch up), then readies it. Redispatch (a dead worker of an
  in-progress job) is unchanged. A leftover hold, then, is of a job readied some other way: its
  `Wait.Reason` is `Leftovers.HoldReason` (the first unsafe leftover and the fix), which the
  board's held line shows, and `Wait.Left` / `Wait.Unsafe` list them all for the expanded pane.
- What rotor left behind is found by `reconcile.Stale` (`rotor reap --stale`, `internal/reconcile/stale.go`),
  over every repo's worktrees: a non-active job's blocking leftovers (`StaleJob`, safety by
  `Leftovers.Unsafe`), review worktrees of an active job not in review (`StaleReview`), orphans
  (`StaleOrphan`: a worktree right under a repo's `WorktreeDir` whose name `dispatch.NamedSerial`
  reads, `<NNNNN>` or `<project>-<NNNNN>-review[-<name>]`, and no job of that repo has; a job
  directory whose spec doesn't parse still counts as its job in every repo; unsafe with a live
  terminal labelled with its serial, when dirty, when its branch has commits or when git fails) and entries whose directory is gone
  (`StaleMissing`), then slot records whose worktree is gone (`StaleSlot`, always safe, freed by
  `slot.Release`). An active job's own worktree, or a review worktree of a job in review, is
  never an item, even with its directory gone. Whether a path git lists sits right under a repo's
  worktree_root, and its spelling there, is `dispatch.UnderWorktreeDir`. Removal is `action.ReapStale` only: prune first
  (`(*Dispatcher).PruneWorktrees`), then `action.Reap` for a job, `RemoveReviewWorktree` for a
  review worktree and `(*Dispatcher).RemoveOrphanWorktree` (teardown with `HookEnv`, `ROTOR_JOB`
  the name's serial, `ROTOR_BRANCH` its branch; the branch is kept) for an orphan; unsafe items
  only with force. The listing takes no lock and works without a core (`StaleReport.NoTerminals`);
  `--yes` takes the board lock. `rotor doctor` warns through `doctor.CheckStale`, fed by the
  `Doctor.Stale` finder `cmd/rotor` wires to `reconcile.Stale` (doctor can't import reconcile).
- Reviewers and the judge each review in a worktree of their own, detached at the commit under
  review: `<worktree_root>/<project>-<NNNNN>-review-<name>` (`-review-judge` for the judge), or
  one shared `<project>-<NNNNN>-review` with `[review] isolate = false`
  (`dispatch.ReviewWorktree`). Create and remove them only with `(*Dispatcher).AddReviewWorktree`
  (setup with `HookEnv`, `ROTOR_WORKTREE` the review worktree, `ROTOR_BRANCH` the job's branch;
  a failed setup removes it on `app.Rollback`) and `RemoveReviewWorktree` (teardown first, never
  keeping it). Find them among git's worktrees with `dispatch.ReviewWorktrees` (symlink-safe);
  they count in a job's leftovers (`Leftovers.Reviews`, always safe) and reap removes them. The
  job's own worktree is never touched during review.
- rotor acts on PR reviews only while `respond_to_reviews` (default on): a review on the PR's head
  not yet sent (`MergeRecord.Reviews`), requesting changes or only commenting, whatever
  `reviewDecision` says, with a body or an unresolved thread it started, is a PR round
  (`merge.unsentReviews`). Reviews by the account rotor's `gh` runs as (the query's `viewer`) are
  rotor's own replies and never count. Only trusted authors' reviews and thread comments count
  (`merge.trusted`: `authorAssociation` `OWNER`, `MEMBER` or `COLLABORATOR`, or a login in
  `trusted_reviewers`, where an entry ending in `[bot]` matches only a `Bot` account); anyone
  else's never reach the worker, since on a public repository anyone can review. While a round's
  replies aren't all posted, no new review round starts. Off, rotor doesn't read reviews at all.
- A review PR round asks the worker to triage each point (`fixed`, `declined` or `asked`,
  `grade.Verdict*`) and write one reply per point, keyed by the thread's or review's node ID, to
  `state/replies/<NNNNN>.json` (`merge.RepliesPath`, parsed only by `merge.ParseReplies`). The
  round's points are recorded at the bounce (`MergeRecord.Replies`), so `rotor job submit`
  checks the file with no network (`merge.CheckReplies`, called from `cmd/rotor` because
  `internal/job` can't import `internal/merge`) until the job is back in merging. The round keeps
  the message it sent (`ReplyRound.Message`), and submit's refusal includes it, because a
  worker dispatched after the bounce never got it.
- Replies to PR reviews are posted only by rotor, from the replies file, once the next push has
  re-adopted the PR (`(*merge.Watcher).postReplies`): one reply per inline thread, one PR comment
  for review bodies, then `gh pr edit --add-reviewer` for each reviewer who requested changes (a
  failure is a note in the detail). Each posted key is recorded in `MergeRecord.Replies` so a
  restart never posts twice. A failure to post never stops the PR being watched (`postNote`
  notes it and `poll` runs). It is retried on time, not passes (`ReplyRound.NextTry`, backoff
  from `postRetryBase`), because a failure's own writes wake the next pass at once. The rest are
  given up after `postGiveUpAfter`, and review is still re-requested. Workers never comment on PRs.
- A merging job holds while any job in its spec's `merges_after` isn't done (`merge.WaitingOn`,
  the subject's `waiting`, read by `find`): no rerun or send-back of failing checks, no
  auto-merge, no stall (its clock starts when the wait ends) and no local accept
  (`merge.WaitError`); conflicts and PR reviews still send it back. `trackWait` keeps the wait in
  `MergeRecord.WaitingOn`, logs its start and end once each, and at the end clears the checks
  record's head so `checkPR` reruns failed checks once, and enables auto-merge under `auto`. A new
  merging step that merges, reruns, bounces for checks or escalates checks `len(t.waiting)`.
  Readying checks `merges_after` with `job.CheckMergesAfter` (no self, missing job, job also in
  `blocked_by`, or cycle through both). The board's card shows `waiting on <NNNNN>` and a failed
  dependency is a `jobCallout` case (`(*Model).mergeWaiting`).
- A merging PR's required checks that were only cancelled (none failed) are infrastructure, not
  the worker's: `checkPR` reruns them up to `merge.MaxCancelledReruns` times per head
  (`ChecksRecord.Cancelled`), never bounces the job and spends no attempt. Cancelled again past
  that, or not rerunnable, it logs `escalate.CancelledDetail` once per head (`GaveUp`) and leaves
  the job in merging, where its stall timer runs; escalate turns it into `rotor: cancelled
  <NNNNN>`. A failure gets its one rerun (cancelled checks beside it rerun too), then bounces with
  only the failed checks. The board shows `merge.CancelledLabel` while it reruns them.
- A merging PR is behind when GitHub says `BEHIND` or the compare API (`gh api --hostname <host>
  repos/<o>/<r>/compare/<base>...<head>`, `(*merge.Watcher).compare`) says `behind_by > 0`, so it
  is found whatever the base's branch protection says. `updateBranch` runs `gh pr update-branch`
  once per (head, base tip) pair (`MergeRecord.Updated`, `UpdatedBase`): a landing moves the base,
  and the next pass updates every other behind PR of the repo. A failed compare counts as not
  behind and is logged once per head (`MergeRecord.CompareFailed`).
- A local accept (`merge.MergeLocal`, board key `m`, `rotor job merge`) lands one target
  commit: with `local_squash` a new commit on HEAD (`gitx.Git.MergeTree` + `CommitTree`, message
  `CommitTitle`, the PR body from `jobBody` and a `Rotor-Job: <NNNNN>` trailer), otherwise the
  branch tip or a confirmed two-parent merge commit. The target is built without touching the
  main checkout, saved in the merge record (`MergeRecord.Landing`) before anything moves, and
  only then is the checkout fast-forwarded to it (`git merge --ff-only <target>`): never
  `git merge` into the checkout itself. A rerun whose recorded target is in HEAD only finishes
  the done transition; a new branch tip gets a new target. With `local_push` it first fetches
  and fast-forwards the default branch (`syncBase`; local commits the remote lacks are a
  `*merge.BaseAheadError`), then pushes the target (`gitx.Git.PushCommit`, never forced; a
  rejection is `*merge.RemoteMovedError`) before the checkout moves, so a crash after the push is
  finished by the next run's fetch. A conflict changes nothing: `MergeLocal` records it
  (`MergeRecord.LocalConflict`, with the stay in merging) and logs it once, and the merge
  watcher's next pass sends the job back through `prBounce` (a PR round, counted against
  `max_pr_rounds`) with `grade.JobConflictFeedback` of no URL. The CLI and board never send to
  terminals themselves. Under `merge_policy = "local"` without `local_push`, dispatch cuts a new
  branch from the local default branch (`refs/heads/<default>`, after the usual fetch and
  fast-forward), since local merges never reach the remote; otherwise from `<remote>/<default>`.
- Under `local_accept = "auto"` (`config.AcceptAuto`; valid only with `merge_policy = "local"` and
  `local_push`; ask `Config.AutoAccept()`, never the keys) the merge watcher lands a merging job itself (`(*merge.Watcher).autoLand`) through
  the local accept's own landing (`mergeLocal`, merge commits confirmed) with a push gate
  (`pushGate`, `prePush`) a person's accept never has. Its progress is the merge record's `Auto`
  (`merge.AutoLand`, per stay in merging, written only on change; `State` one of the `merge.Auto*`
  states). The board shows `merge.AutoStatus` of it (`Files.Autos`, `merge.LoadAutoLands`; a record
  of an earlier stay counts as none) as a merging card's state and on the status line
  (`(*Model).autoStatus`), and `m` still offers a person's accept. A busy main checkout (`*merge.DirtyError`, `*merge.BranchError`,
  `*merge.BaseAheadError`) waits, logged once per stay, and after `stall_after` from `BusySince` logs
  one `stalled:` per branch tip; a `*merge.RemoteMovedError` retries next pass; any other refused
  push (`*merge.PushError`) logs one `stalled:` per target and that target is never pushed again
  (`AutoLand.PushFailed`); a conflict bounces in the same pass (`localConflict`, which first stops
  a recorded pre-push verify, `stopRecordedVerify`). It lands only the commit that was approved:
  the branch tip must be the approving review report's `SHA`, else the head grading last found
  satisfied (`grade.LoadGradedHead`, `state/graded/<NNNNN>.head`, written by the grader on every
  satisfied non-spike verdict; it covers review off and a waived review), or the job holds
  (`merge.AutoUnapproved`, `approvedTip`) with one `stalled:` per tip, since the worker stays
  live in merging. The check runs before the fetch and again in `prePush` on the tip the landing
  was built from (`Landing.BranchTip`), never only on a tip read earlier. The graded head is the
  commit the graders judged: every grader record (ticket, whole-unit, verify gate) saves the
  branch head at launch (`Record.Head`, `(*Grader).branchHead`), and `saveGradedHead` keeps it
  only when all of the round's agree, else none; never the branch tip at collection. An unapproved
  hold and a refused push are `jobCallout` cases (`(*Model).autoCallout`, `m merge`). Stays in merging are counted by `merge.MergingRound`, the board's and the
  watcher's one rule.
- An auto-accept target built on a base the graded branch tip doesn't contain is pushed only after
  a satisfied pre-push verify (`verifyGate`, `AutoLand.Verify`, `merge.LandingVerify`, one run per
  target): `merge.Verifier` (the real one `merge.TerminalVerifier`, wired on the board's
  `Watcher.Verifier`) runs `rotor grade verify --landing <NNNNN>` (`grade.LandingVerifyArgs`, no
  touches check, verdict to `$ROTOR_VERDICT` = `merge.LandingVerdictPath`) in a terminal labelled
  `hc.RoleVerifier` (a `Terminal.Judges()` role) and `hc.LabelJob`, tab `v-<NNNNN>`, in
  `dispatch.LandingWorktree` (`<project>-<NNNNN>-review-landing`, `config.LandingName` a reserved
  reviewer name like `JudgeName`; made and removed with
  `AddReviewWorktree` / `RemoveReviewWorktree`, so leftovers, reap and resume treat it as a
  review worktree; `reconcile.Stale` leaves a merging job's alone). A needs-revision verdict sends
  the job back like failing checks (an attempt against `max_attempts`, feedback sent once,
  `LandingVerify.Sent`); a run that ends with no verdict logs one `stalled:` per target and pushes
  nothing. The run is stopped on `app.Rollback` in every outcome. A person's accept never verifies.
- A merging job's PR body ends with `## Review notes` (`merge.ReviewNotes`) when its approving
  report has advisory findings or failed reviewers.
- The code review step is `review.Stage` (the reconciler's `Reviewer`, action `Review`). A review
  round is the job's n-th entry into review (`review.RoundOf`); every enabled reviewer starts at
  once, the judge only once each has reported or failed, and each agent's progress is its record,
  `state/reviewers/<NNNNN>-<name>.json` (`review.RecordPath`, `-judge` for the judge). Reviewers
  carry `hc.RoleReviewer`, the judge `hc.RoleJudge`, both with `hc.LabelJob` and
  `hc.LabelReviewer` (the reviewer's name, or `judge`); their tabs are `r-<NNNNN>-<name>` and
  `j-<NNNNN>`. A terminal that judges a job's work rather than doing it is `Terminal.Judges()`
  (grader, reviewer, judge): use it, not a role comparison, wherever a worker is told apart. An
  agent writes to `$ROTOR_FINDINGS` (`state/findings/`, live, removed when the job leaves
  review); rotor keeps each reviewer's findings and the judge's report per round in
  `state/reviews/` (`review.RoundPath`) and the last report in `state/reports/<NNNNN>.json`
  (`review.ReportPath`, `review.LoadReport`), never removed, reap included. Unusable output gets
  one more agent, then the reviewer counts as failed (the judge still runs) or, for the judge,
  the job fails. Send-backs (review → in-progress) count against `max_review_rounds`
  (`review.SentBack`, reset when the job is redispatched from ready), never `max_attempts`.
- Only a person waives review: `rotor job waive <NNNNN> --reason "<why>"` (board key `W`), both
  through `action.WaiveJob`. It moves a job in `review`, or failed at review, to `merging` as the
  human actor, with the transition's detail `waived: <reason>` (`action.WaivedDetail`), records
  the reason on the last report (`review.Waive`, `Report.Waived`; `merge.ReviewNotes` then lists
  its blocking findings as waived in the PR body) and stops what review left
  (`(*review.Stage).Stop`, on `app.Rollback`; a failure is a note, not an error). `failed →
  merging` is a human-only rule that `job.Transition` allows only when the job's last move into
  failed came from review (`job.FailedFrom`, the event log's raw strings). The command refuses
  when `$ROTOR_ROLE` or `$ROTOR_JOB` is set (`action.PersonOnly`, a guard, not security): mgmt
  may suggest a waive, never run one. It takes no board lock, so it works beside a running board.
  The `rotor: failed` escalation of a job failed at review names the stage and the report
  (`Escalation.Stage`, `Report`: `rotor: failed <NNNNN> at review - see <data>/state/reports/<NNNNN>.json
  and ...`), and the mgmt skill has a section for that line.
- A repo's `shared_touches` (`rotor.toml`, `Config.SharedTouches`) are paths many jobs add to at
  once. Jobs still declare them in their touches (the outside-touches check and the planner see
  them), but the overlap check (`overlapping` in `internal/reconcile/plan.go`, through
  `unit.claimed`) leaves out every entry `touches.Covered` says the job's repo's shared globs
  cover: a plain path one matches, or an entry equal to one. A broader glob over a shared path
  still holds, and a `Wait`'s `Paths` never names a covered entry. Overlap is the only thing
  shared touches change; conflicts on them go to the merge-time conflict send-back.
- With a repo's `diff_holds` on (`rotor.toml`, `Config.DiffHolds`, default off), an active job in
  `merging` holds a ready job only when its branch's real diff reaches the ready job's touches:
  a changed, added or deleted file (`GitFacts.Changed`, its own files that `shared_touches` cover
  left out) that one of the ready job's claimed globs matches (`touches.Match`); `Wait.Paths`
  then names those globs. Jobs in any other active status, and a merging job whose diff git
  couldn't give (`GitFacts.Diffed` unset), hold by declared touches. `Observe` gathers the diff
  (`diffFacts`: `gitx.Git.DiffFiles` of `<remote>/<default>...refs/heads/<branch>` in the job's
  repo, the default branch itself without a remote) only for those merging jobs, so the plan
  stays pure (`State.diff`). A dispatch that went ahead past such a job carries the action reason
  `released past <NNNNN>[, ...]: its diff misses our touches`, which the executor logs as
  `dispatch: <reason>`. Nothing stops or re-holds a released job: a later collision is the
  merge-time conflict send-back's.
- Two jobs of one repo overlap by declared touches through `job.Overlap` (`job.Claimed` drops
  what `shared_touches` cover), shared by `internal/reconcile` and `internal/merge`. Every
  send-back from merging (conflict and PR review through `prBounce`, failing checks through
  `bounce`) appends `(*merge.Watcher).releasedNote`: the active jobs of the job's repo whose
  declared touches overlap its own (only a `diff_holds` release lets one start), each with its
  touches (`grade.ReleasedNote`), and to keep out of them or raise a `rotor concern`. With none
  the message is unchanged.
- When a merging job's diff (`GitFacts.Changed`, diff_holds on) reaches the claimed touches of
  another active job of its repo whose declared touches overlap its own, the plan (`collisions`,
  pure) emits a `Collision` action on the merging job and the executor logs its reason,
  `<NNNNN>'s diff now reaches <MMMMM>'s touches: <files> (head <sha12>)`
  (`reconcile.CollisionDetail`), as an event and nothing else: no record, no backoff. It is logged
  once per pair and head: `Observe` reads the logged ones back (`reconcile.Collided`,
  `State.Collided`), so neither the next pass nor a restart repeats it.
- The reconciler's decisions are a pure `plan(state) -> []action`; side effects happen in the
  executor.
- `git worktree list` prints symlink-resolved paths, and a job's configured worktree may go through
  a symlink (macOS's `/tmp`). Match a worktree against git's list with `dispatch.HasWorktree`,
  never `slices.Contains`; the reconciler does it in `Observe`/`JobLeftovers` (`jobWorktrees`) so
  the plan stays pure.
- Terminal labels and roles are the constants in `internal/hc/labels.go` (`hc.LabelProject`,
  `hc.RoleWorker`, ...). Never write label strings inline.
- Open and close agent tabs with `app.OpenTerminalTab` / `app.CloseTerminalTab`. They handle a
  missing app, wait for the app to show the terminal, and roll back on failure. Don't call
  `tab.new` and `terminal.run` separately. A program that exits before the app shows it (a
  verify command that fails at once) counts as started, not as a failure: the returned `Tab` has
  no `Terminals`, and the caller collects its result and closes the tab as for any finished one.
- `rotor init` finds a role's tab (`mgmt`, `planner`, `board`) by its terminal's `herdr.tab`
  label while the core holds the terminal, and by the tab's name (`window.roleTab`) when the
  core has lost it (a core restart) or it exited: the role's command restarts in that tab
  rather than a new one, unless the tab shows the terminal running init. With no recorded space
  open, init adopts the single-tab space it runs in (`$HC_TERMINAL_ID`, `Init.Self`).
- A role's live Claude Code session is its record, `state/roles/<role>.json` (`internal/role`:
  `role.Path`, `role.Load`, `role.Save`, which writes only on change). Only Claude Code's
  `SessionStart` hook writes it, through the hidden `rotor role session`, which init installs in
  the main checkout's `.claude/settings.local.json` (gitignored; `setup.SettingsPath`) and which
  records only when `$ROTOR_ROLE` (`role.Env`) is `mgmt` or `planner`. init sets `ROTOR_ROLE` on
  the mgmt and planner terminals it starts, never on the board, workers or graders. Code that
  needs a role's session reads the record. `rotor role session` always exits 0 (errors go to
  stderr) and prints to stdout, which goes into the agent's context, only when `$ROTOR_ROLE` is
  `mgmt` or `planner`: one line of Claude Code's SessionStart hook JSON
  (`role.HookOutput`) whose `additionalContext` (`role.Context`) names the role and its skill, even
  when recording fails. Change what a role session is told there; keep it a pointer to the skill,
  not a copy of it.
- The installed skills (`.claude/skills/rotor-mgmt`, `rotor-planner` in the primary repo's main
  checkout) are generated, gitignored (`setup.Ignored`) and always the running binary's version.
  Only `skills.Install` writes them (a missing or differing one; a symlinked skill directory, or
  any directory on the way, is `Linked` and left alone, so rotor's own repo keeps linking them to
  `skills/`), called from init and from `rotor role session` for mgmt, planner and shaper
  sessions (a failure goes to stderr, never stdout). `skills.Check` reads the same states without
  writing; `doctor.CheckSkills` reports them for the primary repo only. A skill git still tracks gets `skills.UntrackCommand` printed (init) or reported;
  rotor never stages or commits. Project rules for mgmt and the planner go in the project's
  `AGENTS.md`, never in the installed copies.
- When init starts mgmt or the planner (no live terminal), it resumes the role's recorded session
  with the role's `resume` command (`config.Agent.Resume`, `{session}` set to the id) if the
  session's transcript exists (`Init.Transcript`, real one `cost.Find`) and init doesn't run with
  `--fresh` (`Init.Fresh`); otherwise it runs `command`, any `{session}` in it a fresh UUID
  (`dispatch.ExpandSession`). `resume` defaults to `config.DefaultResume` only while the role's
  `command` is the default `claude`: a non-claude agent without `resume` starts fresh, and the
  planner inherits mgmt's `resume` with its `command`. A live role terminal is never restarted.
  Only mgmt and the planner take `resume`. Resuming a recorded session goes through
  `dispatch.ResumeArgv` (`ErrNoResume`, the transcript check), shared with shaping sessions.
- A draft job's shaping session is `action.ShapeJob` (`rotor job shape <NNNNN>`, board key `B`),
  for a `draft` only: the planner's agent (`Config.Planner`, its `command`, or its `resume` for
  the recorded session when the transcript exists) in the primary repo's main checkout
  (`cfg.ForRepo("")`, where init installs the SessionStart hook, the skills and the access
  entry; never the job's repo's, which has none of them), in tab
  `s-<NNNNN>` (`action.ShapeTab`), labelled `hc.RoleShaper` and `hc.LabelJob`. A live one is
  focused, never started twice; its finished terminals are closed before a new start. Its env is
  `ROTOR_ROLE=shaper` (`role.Shaper`), `ROTOR_SHAPING=<NNNNN>` (`role.ShapingEnv`),
  `$ROTOR_JOBS` and `$ROTOR_PROJECT`, plus, for a job of a repo other than the primary,
  `ROTOR_SHAPING_REPO` and `ROTOR_SHAPING_CHECKOUT` (`role.ShapingRepoEnv`,
  `role.ShapingCheckoutEnv`: the job's repo and its main checkout); never `ROTOR_JOB` (a worker's) nor `ROTOR_ROLE=planner`
  (it would take over the planner's record). `rotor role session` records its session per job in
  `state/shapers/<NNNNN>.json` (`role.ShaperPath`, `role.LoadShaper`, `role.SaveShaper`) and
  tells it the job and the rotor-planner skill (`role.Context(role, job, repo, checkout)`, which names the job's repo and checkout when set). A shaper is neither
  `Terminal.Judges()` nor the job's worker: code that finds a job's worker or leftovers among
  the terminals labelled with it skips `Terminal.Shapes()` (the reconciler's `terminals`,
  redispatch, reap, the board's `jobWorker`). rotor never closes a live one's tab: the human
  does. Whether a job can be shaped is `action.Shapeable`, for the command and the board alike. On the
  board `B` ("B brainstorm", offered when `action.Shapeable` is nil) runs it with the job's repo
  config, refuses a second `B` on a job while one is still opening (`Model.shaping`, cleared by
  `shapedMsg`), attaches as `f` does when headless, and works on a read-only board (`mutates`);
  the expanded pane names a live shaping session (`(*Model).jobShaper`).
- Cleanup and rollback run on `app.Rollback(ctx)`, never the caller's context: after a cancel
  (the board quitting) the caller's context makes every cleanup call fail at once. The
  `hctest`/`apptest` fakes return `ctx.Err()` on a done context, so tests catch this.
- A job's inbox is `internal/inbox` (`inbox.Dir`: `state/inbox/<NNNNN>/`, `pending/` and
  `delivered/`), keyed by the job's serial, never the terminal: its worker gets `$ROTOR_INBOX`
  (`inbox.Env`, set in `launch`) and settings with PostToolUse and Stop hooks running
  `<rotor binary> inbox --hook` (`dispatch.InboxHooks`), which hand pending messages over and move
  them to `delivered/` (`inbox.Hook`). A hook's note (`inbox.Note`, starting `inbox.NotePrefix`)
  names the files and never carries their text; the worker prompt says such notes are rotor's and
  outrank the plan. `rotor inbox --hook` only reads and moves files (no core, no network) and always
  exits 0. Graders, reviewers and the judge get no inbox.
- Messages to a live agent go through `dispatch.Tell(ctx, core, data, serial, terminal, text)`;
  only `Tell` and the first prompt type into terminals. `Tell` types into an idle (or done) agent
  through `hc.SendWhenReady` (`dispatch.Typed`), writes to the job's inbox for a busy one
  (`dispatch.Queued`) and reports `dispatch.Gone`; queued counts as sent (feedback records are
  marked sent, answers cleared, the event's detail gets `dispatch.QueuedDetail`), so a busy worker
  is never an error or a retry. Park a gone worker's text under `state/` (see `answers/`,
  `feedback/`) for the next worker's first prompt. Each pass the reconciler's `deliverMail`
  (before `Plan`, none while the account hold holds) types one pointer for an idle worker with
  pending mail (`dispatch.TellPending`: delivered first, moved back to pending when busy, gone or
  failed) and logs `reconcile.MailDetail`. The other typists are the first prompts (dispatch,
  graders, reviewers), `resumeAgents`' resume note and the escalation relay to mgmt, all through
  `hc.SendWhenReady`, whose `terminal.send` `if` accepts only `idle` or `working` (a `done`
  terminal needs a status check first).
- A person or mgmt steers a running worker with `rotor job tell <NNNNN> <message>` (board key `T`
  on an in-progress job, `modeTell`), both through `action.TellJob`: `dispatch.Tell` of
  `action.TellMessage`, or, with no live worker, waiting feedback after any already waiting; it
  logs `tell: <outcome>: <text>` and refuses a draft, ready or done job (`action.Tellable`). The
  command refuses a job's worker or judging agent (`action.TellerOnly`: `$ROTOR_JOB`,
  `$ROTOR_GRADING`), but not mgmt.
- Reconciler steps must be idempotent across restarts. Keep per-job progress in a record
  under `state/` (`workers/`, `graders/`, ...) and count rounds from the event log, so a restart
  never starts a second agent or sends a message twice.
- Any write under the data directory's `jobs/` or `state/` wakes the reconciler for another pass (`reconcile/run.go`,
  `relevant`). A record written during a pass must be written only when its content changes, or
  the board loops; refresh a heartbeat field at most every `reconcile.DefaultResync`.
- A board key and its `rotor job` command call the same `internal/action` function. Add job
  commands to `rotor job` and write `rotor job` in prompts, messages and docs. The escalation
  line is `rotor: job-done`. Open a file in the editor with `action.EditorCommand` (`$EDITOR`,
  else `vi`); the board runs it through `tea.ExecProcess`, a command runs it with the terminal
  attached.
- Fakes: `internal/hc/hctest` (in-memory `hc.API` and an in-process socket server) and
  `internal/app/apptest`. Keep the fakes as strict as the real core, so they reject what it
  rejects (e.g. an `if` other than `idle` or `working`).
- The board's global state (drafts, the inbox badge, the core, the reconciler, notices, rotor's
  version) lives in the header and the status bar (`internal/tui/header.go`), never in the detail
  pane or between it and the footer. The header has the project and drafts on the left and the
  core, the inbox badge and the terminal count on the right; it drops its lower-priority parts
  (`headPart.drop`) rather than cut a word. The version sits muted at the status bar's far right,
  dropped first when room runs out. `Render` puts a blank line after the header block (header,
  banners, filter) on boards of `minGapHeight` lines or more; it is part of `top`, so every view's
  y origin (`len(top)`) already counts it.
- The board's default view is the attention list (`attention`, sections from `sections()`);
  `v` switches to the kanban (`m.kanban`), whose layout and `b` draft toggle are unchanged. A job
  is under **Needs you** exactly when `jobCallout` returns a callout, whatever its status: change
  what needs a person there, never in the list. The rest go by status (Running, Queued, Drafts,
  Done). Each section carries a `┃` rail along its rows coloured by its meaning (`group.rail`,
  set in `sections()`: `stRailWarn`, `stRailInfo`, `stRailMuted` from `applyTheme`), so a new
  section picks a rail there. The rails show only when the pane sits beside the list (at
  `NarrowWidth` and wider), not in the narrow layout or on the kanban. Beside the detail pane a `│` divider in `stBorder` separates the
  list from it (`paneGap`).
- The board's footer lists only the selected job's action keys (`actionHints`) and `navHints`.
  Every board key is listed in the `?` overlay's groups (`helpGroups`, `internal/tui/help.go`):
  a new key goes there, and a new card action also in `jobHints`.
- The detail pane (`internal/tui/detail.go`) leads with what needs a person. Anything a job
  waits on a person for (a question, a failure, a PR to review or merge, a worker to reap) is a
  case of `jobCallout`, whose keys are a subset of `actionHints`; facts only needed when digging
  (PR refs and checks, every ticket, every event) go in the expanded pane (`m.expanded`, `tab`).
  A card's second line has one state (`cardState`, a glyph and a short phrase). On the attention
  list at `NarrowWidth` and wider the pane sits right of the list (`listWidth`), full height, with
  the worker's screen (`s`) under its body; narrower, and on the kanban, it sits under the board.
  `detail` takes the pane's x origin, so its hits land where it is drawn.
- Code review on the board (`internal/tui/review.go`) reads `Files.Reviews` (the last report,
  and the reviewers' records while in review, loaded through `internal/review`). A job in review's
  card state is `reviewing <finished>/<total>` (a failed reviewer counts as finished; the total is
  `cfg.Reviewers()`), then `judging`; back in progress after a send-back it is
  `changes requested (round <n>/<max>)` (`review.SentBack` of `max_review_rounds`). A job failed
  at review (`job.FailedFrom`) is the `jobCallout` case with `W waive`, `R retry` and `e report`;
  a reviewer that failed in a round is never a callout, only a line in the expanded pane, which
  lists each reviewer's status and the report's findings by severity (rejected ones counted).
  `W` opens the waive form (`modeWaive`, the answer form's text area) for the reason; `e` opens
  the review report for a job in or failed at review, a done spike's report otherwise.
- Board colours come from the slots of a `Theme` (`internal/tui/theme.go`: `text`, `muted`,
  `surface`, `border`, `accent`, `info`, `ok`, `warn`, `held`, `err`), chosen by meaning. Every
  style is built in `applyTheme`; never write a `lipgloss.Color(...)` or a glamour colour string
  outside `theme.go`. A new style gets its slot there. Paint a line on the surface (the selected
  card, the callout) with `onSurface`, which keeps the background through the styles inside it;
  a theme with no `Surface` (`ansi`) gets bright black there, so the selected card always shows as
  a block. Pills (the attention list's headings; the header has none) are `stPill`, footer keys
  `stKey`.
- Code review settings (`[review]`, `[review.judge]`, `[[reviewer]]`, top-level
  `max_review_rounds`) are read only through the resolved view in `internal/config/review.go`:
  `cfg.Reviewers()` (the enabled reviewers in order: rotor's five defaults, each replaced by a
  project reviewer of its name, then the project's own, every command resolved),
  `cfg.ReviewCommand()` and `cfg.JudgeCommand()`. Never read `cfg.ReviewerConfigs` or a raw
  `Command` field elsewhere: the fallbacks (reviewer → `[review]` → `[grader]`) live there.
- Review prompts live in `internal/review/prompts/`: `frame.md` wraps every reviewer's focus,
  `judge.md` is the judge's prompt, and `<name>.md` is each default reviewer's focus
  (`review.DefaultFocus`). The frame and the judge's prompt are rotor's: a project changes only a
  reviewer's focus (`[[reviewer]]` `prompt` or `checks`, `review.Focus`), never them. A
  reviewer's findings file and the judge's report are parsed only through `review.ParseFindings`
  / `review.ParseReport` (an unusable one's reason is `review.Problem`).
- Personal choices (the board's theme) go in the user config file, `config.User`
  (`internal/config/user.go`, `$XDG_CONFIG_HOME/rotor/config.toml`), never in the project's
  checked-in `rotor.toml`. The board's theme is `tui.ChooseTheme`: `$ROTOR_THEME`, else the user
  config's `theme`, else `catppuccin` (`DefaultTheme`).
- Older herdr-app versions reject arguments they don't recognise. When adding an optional
  argument to an app call, retry without it on an "unknown argument" error (see #20). They also
  lack newer commands: when a command is missing (`app.IsUnknownCommand`, e.g. `tab.move`), skip
  what it does, say so, and carry on rather than fail.

### Releases

- Versions come from the conventional commits on main: release-please
  (`.github/workflows/release-please.yml`) keeps a release PR open, and merging it tags `v<x.y.z>`
  and builds and uploads the binaries in the same run. `release.yml` is only for re-running a
  failed build (`workflow_dispatch` with the tag). Before 1.0 a `feat` bumps the minor version.
- No secrets are involved: the workflows use their `GITHUB_TOKEN`, whose pushes and PRs trigger
  no workflows, so a flow that needs CI starts `ci.yaml` itself (`just ci-dispatch`,
  `just vendor-hash-apply`).
- Don't edit versions (`flake.nix`, README's pinned tag, `.release-please-manifest.json`) or
  `CHANGELOG.md` by hand.
- A job's PR title, and so its merge commit, is `<type>(<slug>)[!]: <title>`. The spec's
  `type` (default `feat`) and `breaking` fields choose the bump; see
  `docs/agents/issue-tracker.md`.

### Testing

- Tests that run the CLI unset `ROTOR_JOB`, `ROTOR_TICKET`, `ROTOR_GRADING` and `ROTOR_PROJECT`:
  workers run `just test` with them set. `testutil.DataHome` (so `testutil.GitRepo`) clears
  `ROTOR_PROJECT` for every test; a test that wants one sets it after.
- Tests never touch the user's data directory: `testutil.GitRepo` points `$XDG_DATA_HOME` at a
  temporary directory (`testutil.DataHome`, one per top-level test), `cmd/rotor`'s `TestMain`
  sets one for the package, and a test that builds a `config.Config` by hand sets its `Data`.
  In `cmd/rotor` tests, `dataDir(t, repo)` is the project's data directory.
- `hctest.Fake.After(method, fn)` replaces that method's hook; it doesn't add one. The test
  helpers' default `terminal.run` hook adopts the terminal into the app's tab, so a test that sets
  its own (`env.onWorkerRun` in `internal/dispatch`, a `core.Finish` for "exits before shown")
  must add the terminal to its tab and set the trust prompt itself, or the launch times out at
  "app never showed".
- Test git behaviour against a real repository with a bare `origin` (see
  `internal/merge/merge_test.go`) rather than canned git output; canned `GH` output is fine.
- The `gh` fakes answer by the joined arguments, so a new `gh` call on an existing path (doctor's
  `gh repo view --json url`, merge's `gh api ... compare/`) needs a canned reply in every test
  that reaches it, or the call fails there: add it to the shared helpers (`compareCmd` in
  `internal/merge/merge_test.go`), not test by test.
- macOS path bugs (its `/tmp` is a symlink to `/private/tmp`) reproduce on Linux: point the path
  under test (`cfg.WorktreeRoot`, or `TMPDIR` for a whole run) at an `os.Symlink` to a real
  directory under `t.TempDir()`.
- Board goldens live in `internal/tui/testdata`; regenerate with `go test ./internal/tui -update`.
  `golden()` strips ANSI, so assert styles (dim, struck-through) in code.
- The board's styles are package globals that `applyTheme` rebuilds, and `New` applies the model's
  theme (the default when it is zero). A test that checks colours calls `useTheme`
  (`internal/tui/theme_test.go`) after building the model; it restores the theme in `t.Cleanup`.
- Board goldens run under the `ansi` theme, which has plain colours, so they miss bugs that show
  only under hex themes (glamour puts a line's padding inside the colour escape there, so a
  `TrimRight(" ")` on rendered output removes nothing). Width and layout checks for rendered
  markdown also run under a hex theme (`TestMarkdownWidthHexThemes`), measured with
  `ansi.StringWidth`.
- Job cards mark selection only with the surface (`onSurface`), no glyph (`▌` is left only on
  inbox concern cards), so a golden can't show it: check `m.sel`, or the surface escape in the
  raw line.
- Worker prompt goldens live in `internal/dispatch/testdata`; regenerate with
  `go test ./internal/dispatch -update`.
- Review prompt goldens live in `internal/review/testdata`; regenerate with
  `go test ./internal/review -update`.
- Tests that pin wording and lists. A change to that wording or list updates the test with it
  (never drops the expectation), and a planner's ticket names the ones it touches:
  - `TestPlannerSkill` / `TestMgmtSkill` (`skills/skills_test.go`): phrases of the embedded
    `SKILL.md` files, checked with `strings.Contains`. Edit the `want` (or `gone`) list to match.
    The check runs on the wrapped markdown, so keep a pinned phrase on one line of `SKILL.md`.
    It reads only the body; the frontmatter `description` has its own check
    (`TestPlannerSkillDescription`).
  - `TestTicketCommands` (`cmd/rotor/ticket_transition_test.go`): the subcommands of
    `rotor ticket` and `rotor job`. Add or remove the name there.
  - `TestDefaultConfigLoads` (`internal/setup`): uncomments every `# key = value` line of the
    generated `rotor.toml` and compares it to `config.Default`, so commented lines show the real
    defaults. Show an alternative indented (`#   command = ...`) or in prose, never as a second
    `# key = value` line.
  - Worker prompt goldens (`TestWorkerPromptGoldens`, `internal/dispatch/testdata`):
    `go test ./internal/dispatch -update`.
  - Board goldens (`TestGolden*` in `internal/tui`, `internal/tui/testdata`):
    `go test ./internal/tui -update`.
  - Review prompt goldens (`TestPromptGoldens`, `internal/review/testdata`):
    `go test ./internal/review -update`.

### Working a job

- If a ticket needs a change outside its `touches`, keep it minimal and list it under
  "Outside touches" in `$ROTOR_RESULT`.
- A job's branch is cut from `origin/<default>`, and the main checkout's local `main` can lag it.
  To list the job's own changes, diff against `git merge-base origin/main HEAD`, not `main`.
- Writing Go source through a JavaScript template literal (a REPL or script tool) turns `"\n"`
  into a real newline and splits the string literal. Use `String.raw` for such text, and check
  generated Go for broken string literals before committing.
- `rotor` run in a job's worktree reads the main checkout's `rotor.toml`, not the branch's, so
  `rotor doctor` there doesn't show a `rotor.toml` change the job makes. Check it with
  `config.Load` on the worktree's file (or a test) instead.
- If the work creates or changes a convention future agents must follow (an interface to go
  through, a rule, a command), record it in this file in the commit that introduces it; graders
  send the work back when it's missing. One-off discoveries go in the result's notes for future
  agents, not here. Spikes don't get this step: their commits never merge.
- The worker prompt's steps live in `internal/dispatch/prompts/`: `frame.md` holds what every
  kind shares (steps 4-7, with the blocks `conventions`, `verify` and `after` a kind may
  override) and `<kind>.md` each kind's own.
- `rotor ticket done` reads only the commit message's final trailer block. Keep `Rotor-Ticket:`
  and `Co-Authored-By:` on adjacent lines with no blank line between them, or rotor won't see the
  trailer and refuses.

### Issue tracker

Local markdown with YAML frontmatter, see `docs/agents/issue-tracker.md`.
