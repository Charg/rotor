# rotor

Ticket board and dispatcher for coding agents running in [herdr](https://herdr.dev). One Go binary:
a Bubble Tea board plus a CLI that cuts worktrees, starts workers in herdr terminals, grades their
output, and moves jobs from ready to done.

Status: usable, early. rotor runs its own jobs; expect rough edges.

## Install

With nix:

```sh
nix run github:Charg/rotor                      # run the latest main
nix profile install github:Charg/rotor/v0.5.0   # install a release; x-release-please-version
```

or as a flake input, which also gives an overlay (`overlays.default` adds `pkgs.rotor`):

```nix
{
  inputs.rotor.url = "github:Charg/rotor";
  inputs.rotor.inputs.nixpkgs.follows = "nixpkgs";
  # then use rotor.packages.${system}.default
}
```

With Go:

```sh
go install github.com/Charg/rotor/cmd/rotor@latest
```

rotor needs [herdr](https://herdr.dev), `git` and `gh` at run time. `rotor doctor` checks them, and that
the `verify` commands in `rotor.toml` can run (their programs are on PATH, their `just` recipes
exist); `rotor --version` says which build you are running.

## How work is organised

- A **job** (`jobs/<slug>-<NNNNN>/spec.md` in the project's data directory, below) is the unit of work. It moves through
  `draft → ready → in-progress ⇄ needs-input → grading → review → merging → done` (or `failed`):
  grading checks the work against the tickets, review is code review by reviewer agents, and
  merging is the PR (or local merge). Grading, review and merging each send a job back to
  in-progress when it isn't good enough yet. rotor gives a ready job one worktree, one branch and
  one worker agent. A spike goes from grading straight to done, with no review and no PR, and
  review is skipped when `[review] enabled` is off.
- Its **tickets** (`issues/<NN>-<slug>.md`) are the job's checklist, with status `draft`,
  `ready` or `done`. The worker makes **one commit per ticket**, with a `Rotor-Ticket: <NNNNN>/<NN>`
  trailer, and checks it off with `rotor ticket done <NN>`. When every ticket is done it submits the
  job. One grader per ticket judges it, then the job goes through review and merging as one PR. When a job comes
  back for another round, a ticket already judged satisfied keeps its verdict unless the new
  commits touch its files; rotor then runs the verify commands first and grades only the rest.
- The **concern inbox** is a standing job marked `kind: inbox`. It collects the things agents
  notice outside their job as `draft` tickets. It is never readied or dispatched. The human and
  the planner group its tickets into real jobs.

```mermaid
stateDiagram-v2
    direction LR
    state "in-progress" as in_progress
    state "needs-input" as needs_input

    [*] --> draft
    draft --> ready : rotor job ready
    ready --> in_progress : rotor dispatches a worker
    in_progress --> needs_input : rotor job ask
    needs_input --> in_progress : rotor job answer
    in_progress --> grading : rotor job submit
    grading --> in_progress : not satisfied
    grading --> review : satisfied
    grading --> merging : satisfied, [review] off
    grading --> done : satisfied spike, report kept
    review --> in_progress : changes requested
    review --> merging : approved, or rotor job waive
    merging --> in_progress : conflict, failing checks, PR review
    merging --> done : PR merged, or rotor job merge
    done --> [*]

    ready --> failed
    in_progress --> failed
    needs_input --> failed
    grading --> failed
    review --> failed
    merging --> failed
    failed --> ready : rotor job ready
    failed --> merging : rotor job waive (failed at review)

    note right of failed
        rotor job fail, or rotor gives up
        (attempts or review rounds used up)
    end note
```

Tickets have a lifecycle of their own, `draft → ready → done`: `rotor job ready` readies a job's
draft tickets with it, and the worker marks each one done (`rotor ticket done <NN>`) once its one
commit is on the branch. No ticket is dispatched, graded or reviewed on its own.

## Project layout

rotor keeps a project's jobs and its own state outside the repository, in the project's data
directory: `$XDG_DATA_HOME/rotor/projects/<project>/` (else `~/.local/share/rotor/projects/<project>/`,
on macOS too), with the jobs and their tickets in `jobs/` and rotor's records, event log, results
and reports in `state/`. `<project>` is `rotor.toml`'s `project`; the directory records the
checkout that first used it, and rotor refuses a second clone with the same project name until
you give it `$ROTOR_PROJECT` (another name). Checkouts used with an older rotor kept them in
`.scratch/` and `.rotor/`: every command but `rotor doctor` refuses such a checkout until
`rotor migrate` moves them (with no board running and no job in progress).


### Projects of several repositories

A project can span several repositories (an API and its web client, say). List them in
`$XDG_CONFIG_HOME/rotor/projects/<project>/project.toml` (else `~/.config/rotor/...`), the first
being the primary:

```toml
max_workers = 4            # whole-project settings: project, max_workers, stall_after, [mgmt], [planner], [tracker]

[[repo]]
name = "api"
path = "~/code/api"        # absolute, ~, or relative to project.toml

[[repo]]
name = "web"
path = "~/code/web"
```

Every other setting is per repo, from that repo's own `rotor.toml` (`merge_policy`, `verify`,
`setup`, reviewers, ...); a whole-project key set in a `rotor.toml` is ignored, and `rotor doctor`
warns about it. rotor finds the project from any of its repos (or `$ROTOR_PROJECT`), shares one
data directory, worker pool and board, and runs each job in the repo its spec names (`repo: web`;
without it, the primary). `rotor init` run in any repo starts the roles in the primary repo and
gives mgmt and the planner access to the others. `rotor doctor` checks each repo under its name.
Without a `project.toml` a project is the one checkout it runs in.

A change that spans repos is one job per repo. When one repo's change must land before another's
can even be written, the later job is `blocked_by` the earlier. When both can be written at once
and only the later one's CI fails until the earlier merges (live state that uses a module from
another repo), give it `merges_after: ["<NNNNN>"]` instead: both are worked and opened as PRs
together, and rotor holds the later PR from merging, without sending its failing checks back,
until the earlier job is done, then reruns its failed checks once.

### Linking jobs to an external tracker

A job's spec can name the Jira or Linear (or GitHub) issues it comes from: `closes` lists the
issues it finishes and `refs` those it only relates to, each a key (`LIN-123`) or a full `http(s)`
URL. One issue split across several jobs is `refs` on all but the last job and `closes` on it.
rotor never calls a tracker: it puts the references where the trackers' own GitHub integrations
look. Keys need the whole-project `[tracker]` setting (in `project.toml` when the project has
one, else `rotor.toml`); without it only URLs are accepted:

```toml
[tracker]
key = '[A-Z][A-Z0-9]+-\d+'                     # what a bare key looks like (matched whole)
url = "https://linear.app/acme/issue/{key}"     # how to open one
```

`rotor job ready` refuses an entry that is neither a URL nor a match of `key`, and one listed
twice across both fields. The board shows a job's refs on its card and in its details, and `t`
opens them in the browser, as `rotor job refs <NNNNN> --open` does. The job's branch names its first `closes` key, else its first `refs`
key (`rotor/00068-LIN-123-oauth`), and its PR body gets a `## Tracker` section, `Fixes <ref>`
per `closes` entry and `Refs <ref>` per `refs` entry, which Jira's development panel and Linear's
GitHub integration pick up (Linear closes a `Fixes` issue when the PR merges). The PR title is
unchanged.

`rotor init` gives the project a herdr space with three tabs, each a terminal started in the main
checkout. Run from a space with a single tab whose folder is the main checkout (or unset), such as
a fresh project space, it uses the current space and keeps that tab after its own; otherwise it
creates one, and records the space in the data directory's `state/app.json`:

- **mgmt**: a Claude session (skill `rotor-mgmt`) that handles escalations: failed, stalled and
  finished jobs, workers' questions, and new concerns. rotor types escalations into it. It raises
  what it notices as concerns rather than writing jobs.
- **planner**: your tab for planning jobs with an agent (skill `rotor-planner`): shaping them,
  writing specs and tickets, grouping the concern inbox, readying. rotor never types into it.
  `[planner] command` in `rotor.toml` sets its agent (default: mgmt's command).
- **board**: the rotor board, which also runs the dispatcher.

mgmt writes concerns, the planner writes jobs. Re-running `rotor init` adds whichever terminal
is missing and leaves the others; `rotor doctor` warns when the planner isn't running. When it
starts mgmt or the planner again (the agent exited, herdr restarted), it resumes the Claude session
the tab last ran (recorded by a `SessionStart` hook init installs in `.claude/settings.local.json`,
which also reminds each session that it is mgmt or the planner and which skill to use, even after
`/clear` or compaction);
`rotor init --fresh` starts them anew, and a `[mgmt]`/`[planner]` `resume` command adapts it to
another agent.

The `rotor-mgmt` and `rotor-planner` skills in `.claude/skills/` are rotor's, like the rest of what
it generates: init adds them to `.gitignore` and writes them whenever they differ from the running
rotor's, and the same `SessionStart` hook refreshes them each time mgmt, the planner or a shaping
session starts, so an upgrade reaches the agents with no manual step. Edits to them are
overwritten: put your project's rules for mgmt and the planner in its `AGENTS.md`. A skill
directory that is a symlink is left alone. A project that committed the skills before rotor
generated them gets the command to untrack them (`git rm -r --cached .claude/skills/rotor-mgmt
.claude/skills/rotor-planner`) to commit with the new `.gitignore` lines; rotor never stages or
commits.

A new `rotor.toml` gets `verify` from the justfile: `just lint` and `just test`, whichever recipes
exist, prefixed with `nix develop -c` when `just` isn't on PATH but `flake.nix` is there. With
neither recipe init leaves `verify` commented out and warns that workers and graders will skip
verification. With a `rotor.toml` already there, init leaves it alone and warns when its `verify`
commands won't run.

Two more settings, shown commented out in a new `rotor.toml`, prepare and clean up job worktrees
for projects that need more than a checkout (installed dependencies, local env files, containers):

```toml
setup = ["just worktree-setup"]       # in a job's new worktree, before its worker starts
teardown = ["just worktree-teardown"] # in a job's worktree, just before rotor removes it
```

`setup` runs once, when dispatch creates a fresh worktree; a redispatch that reuses a worktree
doesn't run it again. Its commands run in order and stop at the first failure, which fails the
dispatch at step `setup`: the worktree is removed, the job stays ready, and the error names the
failing command with the tail of its output. `teardown` runs wherever rotor removes a job
worktree: in reap, after the job's terminals are closed, and when a dispatch is undone after
setup started (even a setup that failed partway). A failing teardown never keeps the worktree:
the failure is noted in the reap's detail (event log, board, `rotor reap`) or the dispatch error,
and the removal goes on. Both run each command through `sh -c` with the worktree as the working
directory, a 10-minute timeout per command, and `ROTOR_ROOT` (the main checkout), `ROTOR_JOB`
(the job's serial), `ROTOR_WORKTREE` and `ROTOR_BRANCH` in the environment. `rotor doctor`
checks their commands the way it checks `verify`; having none is fine.

rotor reaps a done job's leftovers itself; anything else it left behind `rotor reap --stale`
finds, in every repo of the project: the leftovers of jobs that aren't active (failed, held,
ready, draft), review worktrees of jobs no longer in review, orphan worktrees (under
`worktree_root`, named the way rotor names a job's or review worktree, whose job no longer exists)
and worktrees whose directory was deleted by hand. It lists each as safe or unsafe (a live
terminal, uncommitted changes, branch commits not in the base, or git not answering) and changes
nothing, so it runs beside a board. `--yes` removes the safe ones, teardown first: a job's through
reap, review and orphan worktrees each with teardown, and missing directories with
`git worktree prune` (there is nothing to run teardown in). `--force` also removes the unsafe ones.
Active jobs are never touched, and an orphan's branch is kept. `rotor doctor` warns when anything
is stale.

## Usage

```sh
rotor init                          # Set up this repository for rotor
rotor doctor                        # Check that rotor can run here
rotor                               # Ticket board and dispatcher for coding agents running in herdr
rotor job ls                        # List jobs
rotor job show <NNNNN>              # Print one job and its tickets
rotor job log <NNNNN>               # Print a job's event log, its tickets' included
rotor job ready <NNNNN>             # Mark a draft or failed job, and every draft ticket in it, ready for dispatch
rotor job answer <NNNNN> <a>        # Answer a job worker's question and relay the answer to the worker
rotor job fail <NNNNN>              # Mark a job failed
rotor job merge <NNNNN>             # Accept a merging job: merge its branch into the default branch (merge_policy local)
rotor job focus <NNNNN>             # Show a job's worker in the herdr app
rotor job report <NNNNN>            # Print a done spike's report path (--open opens it in $EDITOR)
rotor job refs <NNNNN>              # List a job's tracker refs and their URLs (--open opens them in the browser)
rotor ticket ls                     # List tickets
rotor ticket show <id>              # Print one ticket
rotor ticket log <id>               # Print a ticket's event log
rotor ticket ready <id>             # Mark one draft ticket ready
rotor reap <NNNNN>                  # Remove a job's terminals, tabs, worktree and local branch (--force for an active job)
rotor reap --stale                  # List every stale worktree of the project, safe or unsafe; --yes removes the safe ones
rotor stats [<NNNNN>...]            # Sum the cost digests reap writes (state/costs/): dollars and tokens per job and kind (--json)
rotor migrate                       # Move an older checkout's .scratch/ and .rotor/ to the data directory
```

Older rotor releases ran each ticket through its own lifecycle. Tickets left in `in-progress`,
`needs-input`, `grading` or `review` by such a release stop the board and `rotor doctor` from
starting until they are finished with that release or set to `ready` or `done` by hand. Old
`failed` tickets load as `ready`.

### Board

The board opens on a list of jobs grouped by what you do with them, each section hidden when
empty:

- **Needs you**: every job waiting on a person (a question, a failure, a PR to review or merge, a
  worker to reap), whatever its status, then the inbox's open concerns.
- **Running**: in-progress, grading and merging jobs that need nothing from you.
- **Queued**: ready jobs, with what blocks them.
- **Drafts**: draft jobs.
- **Done**: collapsed to one line until `d`.

`v` switches to a kanban of status columns and back.

### Board keys

`?` on the board lists every key. The ones that change what the board shows:

- `v`: switch between the list and the kanban.
- `tab`: expand the detail pane (the PR's refs and checks, every ticket with its verdict, every
  event), then hide it, then show it again.
- `s`: show or hide the selected worker's screen beside the detail pane.
- `b` / `d`: show or hide the kanban's draft column, and the done jobs.
- `M`: turn mouse support off or on.

### Themes

The board's colours come from a theme:

- `catppuccin` (default): Latte on a light terminal background, Mocha on a dark one. Each flavour
  is also a theme of its own: `catppuccin-latte`, `catppuccin-frappe`, `catppuccin-macchiato`,
  `catppuccin-mocha`.
- `ansi`: the terminal's 16 colours, so the board follows the terminal's own theme.
- `dracula`

A theme is a personal choice, not a project setting, so it isn't in `rotor.toml`. Choose one with
`$ROTOR_THEME` (`ROTOR_THEME=dracula rotor`), or set it in your user config file,
`$XDG_CONFIG_HOME/rotor/config.toml` (default `~/.config/rotor/config.toml`):

```toml
theme = "dracula"
```

`$ROTOR_THEME` wins over the file. An unknown theme stops the board with the list of valid ones.
No theme paints the screen's background, and `NO_COLOR` still turns colour off.

## Development

The toolchain is a nix flake. [direnv](https://direnv.net/) loads it through `.envrc`; otherwise run
`nix develop` (or one-shot: `nix develop -c just <recipe>`).

```sh
just                # list recipes
just lint           # run every linter (what CI runs)
just test           # run the Go tests
just build          # build bin/rotor (--out ~/.local/bin/rotor to install it, --version <v>)
just install-hooks  # install the prek git hooks
```

### Releases and CI automation

release-please keeps a release PR open on main; merging it creates the release and builds and
uploads the binaries in the same run (`release.yml` re-runs a failed build by hand). Renovate's Go
bumps get their nix `vendorHash` fixed by `vendor-hash-check` and `vendor-hash-fix`. All of it runs
on the workflows' own `GITHUB_TOKEN`: there are no secrets to set up. The one repository setting
it needs is Settings → Actions → General → "Allow GitHub Actions to create and approve pull
requests", so release-please can open its PR.

Generated from <https://github.com/Charg/template>. Pull template updates with `copier update`.
