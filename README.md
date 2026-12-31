# rotor

rotor runs coding agents in [herdr](https://herdr.dev) on your repo while you plan the work.
You write a job. rotor hands it to an agent, checks the result and lands the PR.
One Go binary: a ticket board plus a CLI.

- A **job** is the unit of work: a spec plus a checklist of **tickets**.
- Each job gets one worktree, one branch, one worker agent and one PR.
- The worker makes one commit per ticket, then submits the job.
- **Grading** checks the work against the tickets.
- **Review** is code review by reviewer agents.
- **Merging** opens the PR and watches it until it lands.
- Any stage can send the job back to the worker for another round.

```mermaid
stateDiagram-v2
    direction LR
    state "in-progress" as in_progress
    state "needs-input" as needs_input

    [*] --> draft
    draft --> ready : rotor job ready
    ready --> draft : rotor job park (never dispatched)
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
    failed --> draft : rotor job park (never dispatched)
    failed --> merging : rotor job waive (failed at review)
    failed --> done : its PR was merged by hand

    note right of failed
        rotor job fail, or rotor gives up
        (attempts or review rounds used up)
    end note
```

Status: usable, early. rotor runs its own jobs; expect rough edges.

## Install

With nix:

```sh
nix run github:Charg/rotor                      # run the latest main
nix profile install github:Charg/rotor/v0.6.0   # install a release; x-release-please-version
```

Or as a flake input (`overlays.default` adds `pkgs.rotor`):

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

At run time rotor needs [herdr](https://herdr.dev), `git` and `gh`.
`rotor doctor` checks them, and warns when rotor, herdr-core, the herdr app, `gh` or the agent CLI
is behind its latest release, with a fix that follows how it was installed (a version never fails
doctor). Releases are cached for 6 hours: `rotor doctor --refresh` looks them up again, and
`rotor doctor --offline` (or `ROTOR_NO_UPDATE_CHECK=1`) never touches the network.

## Quick start

```sh
cd your-repo
rotor init      # create the herdr space and rotor.toml
rotor doctor    # check that everything can run
```

`rotor init` opens three tabs:

- **mgmt**: an agent that handles escalations, questions and new concerns.
- **planner**: your tab for writing jobs with an agent.
- **board**: the rotor board. It also runs the dispatcher.

Then:

1. In the planner tab, describe the change you want.
2. The planner writes the job and its tickets, then readies it (`rotor job ready <NNNNN>`).
3. The board starts a worker. Watch the job move; press `?` for keys.
4. When rotor needs you, it tells mgmt. Answer there, or with `rotor job answer`.
5. The job is done when its PR merges.

A **goal** is an outcome that takes many jobs ("port the parser"). The planner writes it with
`rotor goal new <slug>`; a person starts it (`rotor goal start <slug>`), and `rotor goal status`,
`pause`, `resume`, `budget` and `note` inspect and steer it, and `accept`, `reopen` or `abandon`
close it. Goals live beside the jobs in rotor's data directory.

## Shipping

rotor can build what lands and deliver it: an app to a phone over Tailscale, say. A repo's
`[ship]` section in `rotor.toml` turns it on:

```toml
[ship]
build   = ["just apk"]          # copies its outputs into $ROTOR_ARTIFACTS
deliver = ["tailscale file cp $ROTOR_ARTIFACTS/*.apk my-phone:"]
# when = ["app/**"]             # ship only when a matching file changed
# timeout = "30m"               # per command
# keep = 5                      # ship builds whose artifacts are kept
```

When the default branch (`<remote>/<default>`, or the local one without a remote) moves past
the commit last shipped, merges made outside rotor included, the reconciler builds its newest
commit; a burst of merges is one build. With no build yet, it ships the current head. Builds run
one at a time across the project, in a persistent ship worktree (`<worktree_root>/ship`), never
the main checkout, so build caches stay warm. With `when` set, a move that changes no matching
file is recorded as shipped without a build.

`build` and `deliver` are the project's own commands, each run through `sh -c` with
`ROTOR_ROOT`, `ROTOR_REPO`, `ROTOR_PROJECT`, `ROTOR_SHIP_SHA`, `ROTOR_SHIP_PREV` (the
commit last shipped, empty on the first) and `ROTOR_ARTIFACTS`: for build a fresh, empty directory under rotor's data
directory that becomes `state/artifacts/<repo>/ship/<sha>/` once the build passes (a failed
rebuild leaves a kept build as it was), and for deliver that directory. An empty directory after
build is a failed build. rotor keeps the last `keep` builds. `rotor ship --sha <older>` builds,
keeps and delivers that commit without moving what counts as shipped.

A failed build is told to mgmt (`rotor: ship-failed`) with its output's tail and isn't retried
until the branch moves again or you run `rotor ship`. A failed delivery is retried with backoff
(1 minute, doubling to 15); after about an hour of failures mgmt hears once
(`rotor: deliver-failed`) and the retries go on. A newer build replaces a delivery still pending.
`rotor doctor` checks that the commands resolve, the ship worktree and the artifacts directory.

| Command | What it does |
|---|---|
| `rotor ship [--repo R] [--sha X]` | build the head (or X) on the reconciler's next pass, even a commit that failed before |
| `rotor ship deliver [--repo R] [sha]` | deliver a kept build again (the newest by default), replacing the pending delivery |
| `rotor ship status [--repo R] [--json]` | what was shipped, the last build and its outcome, the pending delivery and its next try, the kept builds |

`--repo` defaults to the repo the command runs in. The board's header shows each shipped repo's
state (`ship abc1234 ✓`, `building …`, `ship failed …`, `delivering … (retry 14:05)`); `S` asks
for a build and `L` delivers the newest kept build again.

### Previews

To try a job's change on the device before it lands (best with `merge_policy = "local"`, where
you accept it from the board), a repo's `[preview]` section builds each merging job's branch:

```toml
[preview]
build    = ["just apk-preview"]   # e.g. applicationIdSuffix ".j$ROTOR_JOB", installs side by side
deliver  = ["tailscale file cp $ROTOR_ARTIFACTS/*.apk my-phone:"]
teardown = ["adb uninstall com.example.app.j$ROTOR_JOB || true"]
# when = ["app/**"]               # preview only jobs whose diff changes a matching file
# timeout = "30m"                 # per command
```

When a job enters merging, after grading and review, rotor builds its branch head in the job's
own worktree (warm caches, its slot), and again at each new head while it merges; a restart
never builds the same head twice. Building is the gate, trying it is not: under `pr` and
`auto` the PR opens and auto-merge is enabled only once the preview at the current head has
built, and under `local` the accept notice goes out only then. A failed build sends the job back
to its worker with the output's tail, like a failing check, counted against `max_attempts`.
Delivery doesn't gate: it is retried with backoff and escalates as `deliver-failed` like
`[ship]`'s. With `when` set, a job whose diff against its base changes no matching file gets no
preview and its PR doesn't wait. Previews share ship's build lane, one build at a time, ship first.

The commands get ship's environment with `ROTOR_PREVIEW_SHA` in place of `ROTOR_SHIP_SHA` and
`ROTOR_SHIP_PREV`, plus `ROTOR_JOB`, `ROTOR_BRANCH`, `ROTOR_WORKTREE` and `ROTOR_SLOT` (with
slots). A build's `ROTOR_ARTIFACTS` is a fresh directory that becomes
`state/artifacts/<repo>/preview/<job>/`, holding only the current head's build. When the job is
reaped, done or failed, `teardown` runs with `ROTOR_JOB` set (a failure is noted in the reap,
never retried) and the job's preview artifacts are deleted. `rotor doctor` checks that the
three commands resolve.

| Command | What it does |
|---|---|
| `rotor preview <job>` | rebuild a merging job's preview at its head on the reconciler's next pass, even a head built or failed before |
| `rotor preview deliver <job>` | deliver the job's current preview build again, replacing the pending delivery |

On the board a merging job's card shows its preview (`preview building`, `preview ✓`,
`preview failed`, `preview delivering (retry 14:05)`), and `V` and `U` rebuild and redeliver
it.

## Other front ends

| Command | What it does |
|---|---|
| `rotor board` | open the board, as `rotor` alone does |
| `rotor board --json` | print what the board shows (sections, callouts, states, actions) as one JSON document; `--all` lists the done jobs too |

The document is a snapshot: run the command again when the project's files change. It takes no lock
and writes nothing, so it works beside a running board, and without herdr-core. Its `schema`
number goes up only when a field is removed or changes meaning. `rotor board --help` describes the
fields.

### The herdr-app mod

rotor comes with a mod for the [herdr](https://herdr.dev) app that shows the board as a pane: the jobs
that need you, the running, queued and draft ones, the done ones once you open **Done**, and one
job's callout, PR, tickets and spec. A click on a ticket shows its text. The arrow keys and enter work in
the list, and right and left go to the tickets and back. Its buttons run `rotor` commands: show the
worker, answer, tell, ready, retry and open the PR. It notifies you when a job starts to need you.

```sh
rotor mod install     # write it to ~/.config/herdr-app/mods/rotor, or update it
rotor mod uninstall   # remove it
```

Then open **Rotor board** from the app's command palette, in a space of the project. Run
`rotor mod install` again after updating rotor; `rotor doctor` warns when the installed mod is
another version. Neither command touches a copy you edited unless you pass `--force`, which keeps a
backup in `~/.config/herdr-app/mod-backups`. `uninstall` treats a copy you added files to the same
way.

The mod only shows the board. The board's tab (`rotor board`) still has to run: it runs the
reconciler, and the mod says so when nothing does. Projects on another machine aren't shown.

For everything else, see `rotor --help` and `rotor doctor`.
