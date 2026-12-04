# rotor

Ticket board and dispatcher for coding agents running in [herdr](https://herdr.dev). One Go binary:
a Bubble Tea board plus a CLI that cuts worktrees, starts workers in herdr terminals, grades their
output, and moves features from ready to done.

Status: usable, early. rotor runs its own features; expect rough edges.

## Install

With nix:

```sh
nix run github:Charg/rotor                      # run the latest main
nix profile install github:Charg/rotor/v0.1.0   # install a release; x-release-please-version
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

rotor needs [herdr](https://herdr.dev), `git` and `gh` at run time. `rotor doctor` checks them, and
`rotor --version` says which build you are running.

## How work is organised

- A **feature** (`.scratch/<slug>-<NNNNN>/spec.md`) is the unit of work. It moves through
  `draft → ready → in-progress ⇄ needs-input → grading → review → done` (or `failed`). rotor gives a
  ready feature one worktree, one branch and one worker agent.
- Its **tickets** (`issues/<NN>-<slug>.md`) are the feature's checklist, with status `draft`,
  `ready` or `done`. The worker makes **one commit per ticket**, with a `Rotor-Ticket: <NNNNN>/<NN>`
  trailer, and checks it off with `rotor ticket done <NN>`. When every ticket is done it submits the
  feature. One grader per ticket judges it, then the feature goes to review as one PR.
- The **concern inbox** is a standing feature marked `kind: inbox`. It collects the things agents
  notice outside their feature as `draft` tickets. It is never readied or dispatched. The human and
  the planner group its tickets into real features.

## Project layout

`rotor init` gives the project a herdr space with three tabs, each a terminal started in the main
checkout:

- **mgmt**: a Claude session (skill `rotor-mgmt`) that handles escalations: failed, stalled and
  finished features, and new concerns. rotor types escalations into it. It raises what it notices
  as concerns rather than writing features.
- **planner**: your tab for planning features with an agent (skill `rotor-planner`): shaping them,
  writing specs and tickets, grouping the concern inbox, readying. rotor never types into it.
  `[planner] command` in `rotor.toml` sets its agent (default: mgmt's command).
- **board**: the rotor board, which also runs the dispatcher.

mgmt writes concerns, the planner writes features. Re-running `rotor init` adds whichever terminal
is missing and leaves the others; `rotor doctor` warns when the planner isn't running.

## Usage

```sh
rotor init                          # Set up this repository for rotor
rotor doctor                        # Check that rotor can run here
rotor                               # Ticket board and dispatcher for coding agents running in herdr
rotor feature ls                    # List features
rotor feature show <NNNNN>          # Print one feature and its tickets
rotor feature log <NNNNN>           # Print a feature's event log, its tickets' included
rotor feature ready <NNNNN>         # Mark a draft or failed feature, and every draft ticket in it, ready for dispatch
rotor feature answer <NNNNN> <a>    # Answer a feature worker's question and relay the answer to the worker
rotor feature fail <NNNNN>          # Mark a feature failed
rotor feature merge <NNNNN>         # Accept a review feature: merge its branch into the default branch (merge_policy local)
rotor feature focus <NNNNN>         # Show a feature's worker in the herdr app
rotor feature report <NNNNN>        # Print a done spike's report path (--open opens it in $EDITOR)
rotor ticket ls                     # List tickets
rotor ticket show <id>              # Print one ticket
rotor ticket log <id>               # Print a ticket's event log
rotor ticket ready <id>             # Mark one draft ticket ready
```

Older rotor releases ran each ticket through its own lifecycle. Tickets left in `in-progress`,
`needs-input`, `grading` or `review` by such a release stop the board and `rotor doctor` from
starting until they are finished with that release or set to `ready` or `done` by hand. Old
`failed` tickets load as `ready`.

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
