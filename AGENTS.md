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

A job (`spec.md` in `$ROTOR_JOBS/<slug>-<NNNNN>/`, the `jobs/` of rotor's data directory, never
`.scratch/`, where rotor ignores anything that isn't a job directory) is the unit of work: one
worktree, branch, worker and PR, moving `in-progress → grading → review → merging → done` (or
`failed`, then `superseded` once `rotor job supersede` names the jobs replacing it). Its tickets
are a checklist (`draft`, `ready`, `done`); the worker makes one commit per ticket with a
`Rotor-Ticket: <NNNNN>/<NN>` trailer. Its `kind` (feature, bug, chore, spike, the concern inbox)
chooses its playbook: how it is worked, graded, reviewed and merged (`internal/job`'s package doc).
No code path dispatches, grades or reviews a single ticket.

### Where rules go

- A rule that holds only inside one package goes in that package's doc comment: its `doc.go`, or,
  when adding one, move the package's existing `// Package` comment there (one per package). Read
  the package doc of every package you change.
- A rule that holds across packages goes in `### Conventions` below, short, with a pointer to the
  package doc that holds the detail. A reconciler-wide invariant also goes in the `checks` of the
  `rotor-invariants` reviewer in `rotor.toml`, so code review checks every change against it.



### Conventions

- Jobs and state live in the project's data directory (`Config.Data`: `jobs/` is `home.Jobs`,
  `state/` `home.State`), outside the repository. Build state and tracker paths from `Config.Data`,
  never `Config.Root` (the main checkout, for git, worktrees and the repo's files). See `internal/home`.
- Code that works one job takes the job's repo's config (`(*dispatch.Dispatcher).ForJob`,
  `cfg.ForRepo(f.Repo)`, `repoConfig`), never the primary's or the one the command ran in; only
  project-wide things (data directory, worker pool, event log) stay per project. See `internal/config`.
- Job and ticket state change only through `internal/job` and `internal/ticket` transitions; never
  edit frontmatter ad hoc. Jobs are the unit of work: `reconcile`, `merge`, `grade`, `action` and
  the answer/feedback files take `ticket.JobID(serial)` and reject ticket IDs (`id.IsJob()`).
- A spike returns its recommended follow-ups as proposals, not concerns: its worker writes
  `P<n>-<slug>.md` files in `$ROTOR_PROPOSALS` (`proposal.Dir`, `state/proposals/<NNNNN>/`), checked by
  `proposal.Check` on submit, and the move to done keeps them in the spike's `proposals/`
  (`proposal.KeptDir`). Their IDs are `<NNNNN>/P<n>`; only `internal/proposal` changes a kept
  proposal's `status`, `outcome` and `jobs`. See `internal/proposal`.
- `rotor proposal ls|close|reopen|draft` (`action.ListProposals`, `CloseProposal`, `ReopenProposal`,
  `DraftProposal`, shared with the board) triage a done spike's proposals; only a person or the planner
  runs the changing ones (`action.ProposalTriager`: refused for mgmt, a director, `$ROTOR_JOB`,
  `$ROTOR_GRADING`). A job's `origin` (the proposal it came from) is set only by closing a proposal
  into it (`CloseProposal`, which `draft` calls). See `internal/action`.
- Goals (what a goal director works toward) live in the data directory's `goals/<slug>/`
  (`home.Goals`), never as a job. goal.md's state (`status`, `hold`) changes only through
  `goal.Transition` (other edits `goal.Update`), each logging one event keyed `goal.EventKey(slug)`;
  jobs name their goal in their `goal` field. See `internal/goal`.
- New jobs get their serial only from `job.New` (`rotor job new`), under the ticket lock; never
  compute one with `ls` or by hand. The concern inbox is the one exception: `internal/concern`
  creates it under the same lock with `job.NextSerial`. See `internal/job`.
- A goal director's tick (`ticket.Director`) acts only on jobs it created: a command that moves,
  edits or tells a job calls `action.DirectorMay` before it, and `rotor job relate` is how it points its
  own jobs at others. See `internal/action`.
- Every event a director's tick causes carries its goal and tick: cmd/rotor sets `events.SetSource`
  from `ROTOR_GOAL`/`ROTOR_TICK` before each command. See `internal/events`.
- Behaviour that differs by kind comes from the playbook (`job.PlaybookFor`, `(*Job).Playbook()`);
  nothing outside `internal/job` compares `f.Kind`. Adding a kind: see `internal/job`.
- External effects (core, app, git, gh) stay behind interfaces, with fakes (`internal/hc/hctest`,
  `internal/app/apptest`) as strict as the real thing.
- The reconciler's decisions are a pure `plan(state) -> []action`; side effects happen in the
  executor, and facts from git or the core are gathered in `Observe`. See `internal/reconcile`.
- Reconciler steps are idempotent across restarts: progress lives in a record under `state/` and
  rounds count from the event log, so a restart never starts a second agent or sends twice. Any
  write under `jobs/`, `goals/` or `state/` wakes the reconciler (and the board), so a record
  written during a pass is written only when its content changes.
- Cleanup and rollback run on `app.Rollback(ctx)`, never the caller's context.
- Messages to a live agent go through `dispatch.Tell` (typed when idle, queued in the job's inbox
  when busy, gone reported; a busy worker is never an error or retry). Only `Tell` and the first
  prompt type into terminals, besides the inbox pointer, the resume note and the escalation relay,
  all through `hc.SendWhenReady`. A send-back tells the worker through `dispatch.TellJob`, which
  parks the text (`dispatch.Parked`) while the job's goal is held. See `internal/dispatch`.
- No code path starts an agent while the account hold holds: the plan holds it as `WaitLimited`,
  and a step that starts one itself checks `limit.Held`. An idle agent's turn is read for a refusal
  only through `limit.Check`; a refused judging agent is left as it is. See `internal/limit`.
- Whether a `blocked_by` or `merges_after` job is satisfied comes only from `job.Resolved` (done, or
  superseded with every replacement resolved); never compare a dependency's status to `ticket.Done`.
  A new `blocked_by`/`merges_after` names a superseded job's replacements, not the job
  (`job.CheckNotSuperseded`). See `internal/job`.
- A ready job never starts while an active job's touches overlap its own, except a `diff_holds`
  release past a merging job. See `internal/reconcile`.
- A held goal's jobs never start a worker (ready jobs and dead workers wait as `WaitGoal`, send-backs
  park their feedback through `dispatch.TellJob`); shares never stop a running job: goals split
  `max_workers` by weight (`goal.Shares`, `adhoc_weight`) only at dispatch (`WaitShare`), and a
  borrowed slot comes back when its job leaves the active statuses. See `internal/reconcile`.
- Talk to herdr-core only through `internal/hc` (never the `hc` CLI, which starts a core) and to
  the desktop app through `internal/app`, treating `app.ErrUnavailable` as headless. Open and close
  agent tabs only with `app.OpenTerminalTab` / `app.CloseTerminalTab`.
- Older herdr-app versions reject arguments and lack commands: retry without an optional argument
  on "unknown argument" (#20); on a missing command (`app.IsUnknownCommand`) skip it, say so, carry on.
- Terminal labels and roles are the `internal/hc/labels.go` constants, never inline strings. Find
  terminals by label (`Terminal.Job()`, `hc.ListJob`), tell a judging agent by `Terminal.Judges()`
  and a shaping session by `Terminal.Shapes()`. See `internal/hc`.
- `rotor job shape` (board `B`) opens one planner session per job through `action.ShapeJob`: a
  draft's shaping session, or a done spike's triage session when it has open proposals
  (`action.Shapeable` decides, `action.Triage` tells them apart; `--proposal P<n>` sets
  `ROTOR_SHAPING_PROPOSAL`). Its session start comes from `role.Context` or `role.TriageContext`,
  chosen in `cmd/rotor` from the job's status. See `internal/action`.
- A worker or grader command's `{session}` is expanded only by `dispatch.ExpandSession`; code that
  needs an agent's session reads its record or the event log.
- A goal's measure runs only in its measurer terminal (`director.Measurer.Start`, `rotor goal
  measure`), never inline in a reconciler pass; its history is appended only by
  `director.Measurer.Run` (`goal.AppendMeasure`), and a run without a number is an `err` point,
  never progress or a regression. See `internal/director`.
- A goal director's tick starts only from `director.PlanGoal`'s decision in a reconciler pass
  (`planGoals` adds it to `Decision.Actions` with `Goal` set; `director.Ticker` runs it): its records are `state/director/<slug>/`
  (`tick.json` the current tick, `ticks/` one per collected tick, `results/` the agents' results),
  written only by `internal/director`. Its command is read only through `cfg.DirectorCommand`. A
  tick reaches a checkpoint with its result's `checkpoint` field, never a command of its own, and
  the person's goal commands stay `action.PersonOnly`. See `internal/director`.
- Every `gh api` call passes `--hostname` (`doctor.RepoHost`, or a PR URL's host).
- Make and remove detached worktrees (review, landing, a goal's measure) only with
  `(*dispatch.Dispatcher).AddDetached` / `RemoveDetached` (or the review wrappers
  `AddReviewWorktree` / `RemoveReviewWorktree`): setup, teardown, rollback and slots come with
  them. See `internal/dispatch`. The one exception is a repo's persistent ship worktree
  (`config.ShipWorktree`), made and moved only by `internal/ship`.
- A repo's ship record (`state/ship/<repo>.json`) and kept builds (`config.ShipArtifacts`) are
  written only by `internal/ship` (`ship.Update`); builds and deliveries run one at a time across
  the project, holding its lane (`ship.TryLane`). A person's build or redelivery is a request in
  the record (`ship.RequestBuild`, `ship.Redeliver`), shared by `rotor ship` and the board's `S`/`L`;
  the reconciler starts the work. See `internal/ship`.
- A merging job's preview ([preview]) has a record (`state/preview/<NNNNN>.json`) and artifacts
  (`config.PreviewArtifacts`) written only by `internal/ship` and its leaf `internal/ship/preview`,
  which `internal/dispatch` and `internal/merge` may import (`internal/ship` they can't). Previews
  build through ship's lane, ship first; the merge watcher waits on `preview.Record.Gate` before
  opening a PR, enabling auto-merge or the local accept notice. Previewer terminals are
  `hc.RolePreviewer` with `hc.LabelPreview`, never `hc.LabelJob`. A person's rebuild or redelivery
  is a request in the record (`preview.RequestBuild`, `preview.Redeliver`), shared by `rotor preview`
  and the board's `V`/`U`. See `internal/ship`.
- Compare paths symlink-safely: checkouts with `config.SamePath`, worktrees against
  `git worktree list` with `dispatch.HasWorktree`, never `slices.Contains`.
- A board key and its `rotor job` command call the same `internal/action` function. Add job
  commands to `rotor job` and write `rotor job` in prompts, messages and docs. `rotor goal`
  commands likewise go through `internal/action` (`action/goal*.go`); starting, resuming,
  accepting, reopening or abandoning a goal and changing its budget are a person's (`action.PersonOnly`).
- What a front end shows about a job is decided in `internal/board` (loading its files included),
  which imports no terminal library; `internal/tui` only draws it and handles input. See
  `internal/board`.
- `rotor board --json` prints those decisions for other front ends (the herdr mod): its document is a
  contract with them. `schema` (`boardSchema`, `cmd/rotor/board.go`) goes up only when a field or value
  is removed, renamed or changes meaning, never when one is added; the command writes nothing under
  the data directory. See `internal/board`.
- The herdr-app mod (`mod/rotor/`, JavaScript) is a front end on that document and holds no job rules:
  sections, callouts, states and actions come from it, never from a status the mod compares. What needs
  no window goes in `model.js`, the view in `main.js`; raising `boardSchema` raises `SCHEMA` there with
  it. Its tests (`mod/test/`, `node --test` through `hack/mod-test.sh`, part of `just test`) run it on
  `mod/test/host.js`, a stand-in as strict as the app: teach that a new app call only from the app's
  own `herdr.d.ts` and `gpui-kit.d.ts`. The app isn't in CI: also run `herdr-app check` on a copy of
  the folder (it writes type files into the folder it checks). The check draws only the "Loading"
  state: to check the real view, set `this.board` (and `this.job`, ...) in the copy before `init`'s
  `if (checking()) return`. Package `mod` embeds it, and only
  `rotor mod install` writes it to the app's folder and only `rotor mod uninstall` removes it, never
  init or a session start; a test that reaches the app's folder sets `HERDR_APP_HOME`. See `mod`'s
  package doc.
- Board colours come from `Theme` slots: no `lipgloss.Color` or glamour colour string outside
  `internal/tui/theme.go`. Personal choices go in the user config (`config.User`), never the
  checked-in `rotor.toml`.
- The board copies to the clipboard only through `(*Model).copyText` (OSC 52 plus the local
  `Options.Clipboard`, a fake in tests). See `internal/tui`.
- Code review settings are read only through `cfg.Reviewers()`, `cfg.ReviewCommand()` and
  `cfg.JudgeCommand()` (`internal/config/review.go`); whether a reviewer runs in a round is
  `Reviewer.Applies` over the round's diff. See `internal/review`.
- Read Claude Code transcripts only through `internal/cost`; a new agent role's start note must
  match a `cost.Refs` pattern (a goal director's tick or fork, `cost.GoalRefs`). Past grading verdicts come from `state/rounds/`, never transcripts.
- rotor never calls an issue tracker's API: a job's refs are references only (`internal/job`).
- Import cycles: `reconcile` imports `grade`, `dispatch` and (through it) `doctor`; `review`
  imports `dispatch`. Compute an input where both are importable (`cmd/rotor`, `reconcile.Live`)
  and pass it in. `internal/touches` imports no rotor package; any package may use it.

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
  `ROTOR_PROJECT`; a test that wants one sets it after.
- Tests never touch the user's data directory: `testutil.GitRepo` points `$XDG_DATA_HOME` at a
  temporary directory (`testutil.DataHome`), and a test that builds a `config.Config` by hand sets
  its `Data`.
- Test git behaviour against a real repository with a bare `origin` rather than canned git output;
  canned `gh` output is fine (see `internal/merge`).
- A test's own `terminal.run` hook (`env.onWorkerRun`, a `core.Finish` for "exits before shown")
  must add the terminal to its tab and set the trust prompt, or the launch times out at "app never
  showed". `hctest.Fake.After` replaces a hook, never adds one.
- macOS path bugs (its `/tmp` is a symlink) reproduce on Linux: point the path under test
  (`cfg.WorktreeRoot`, or `TMPDIR` for a whole run) at an `os.Symlink` to a real directory under
  `t.TempDir()`.
- Tests that pin wording and lists. A change to that wording or list updates the test with it
  (never drops the expectation), and a planner's ticket names the ones it touches:
  - `TestPlannerSkill` / `TestMgmtSkill` / `TestDirectorSkill` (`skills/skills_test.go`): phrases of the embedded
    `SKILL.md` bodies; keep a pinned phrase on one line. The frontmatters have
    `TestPlannerSkillDescription` and `TestMgmtSkillDescription`.
  - `TestTicketCommands` (`cmd/rotor/ticket_transition_test.go`): the subcommands of
    `rotor ticket` and `rotor job`.
  - `TestDefaultConfigLoads` (`internal/setup`): commented `# key = value` lines of the generated
    `rotor.toml` show the real defaults; show an alternative indented or in prose.
  - Worker prompt goldens (`internal/dispatch/testdata`): `go test ./internal/dispatch -update`.
  - Board goldens (`internal/tui/testdata`, `ansi` theme, ANSI stripped):
    `go test ./internal/tui -update`.
  - Review prompt goldens (`internal/review/testdata`): `go test ./internal/review -update`.

### Working a job

- If a ticket needs a change outside its `touches`, keep it minimal and list it under
  "Outside touches" in `$ROTOR_RESULT`.
- A job's branch is cut from `origin/<default>`, and the main checkout's local `main` can lag it.
  To list the job's own changes, diff against `git merge-base origin/main HEAD`, not `main`.
- Writing Go source through a JavaScript template literal (a REPL or script tool) turns `"\n"`
  into a real newline and splits the string literal, including on the replacement side of an
  edit. Use `String.raw` on every literal piece: in `` String.raw`a` + `b` `` the
  second literal isn't raw. A backtick ends a `String.raw` template too, so for a Go raw string
  write a placeholder character and `replaceAll` it with a backtick. Check generated Go for broken
  string literals before committing.
- `rotor` run in a job's worktree reads the main checkout's `rotor.toml`, not the branch's, so
  `rotor doctor` there doesn't show a `rotor.toml` change the job makes. Check it with
  `config.Load` on the worktree's file (or a test) instead.
- If the work creates or changes a convention future agents must follow, record it where
  `### Where rules go` says, in the commit that introduces it; graders send the work back when it's
  missing. One-off discoveries go in the result's notes for future agents. Spikes don't get this
  step: their commits never merge.
- `rotor ticket done` reads only the commit message's final trailer block. Keep `Rotor-Ticket:`
  and `Co-Authored-By:` on adjacent lines with no blank line between them, or rotor won't see the
  trailer and refuses.

### Issue tracker

Local markdown with YAML frontmatter, see `docs/agents/issue-tracker.md`.
