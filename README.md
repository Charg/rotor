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
    failed --> merging : rotor job waive (failed at review)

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

For everything else, see `rotor --help` and `rotor doctor`.
