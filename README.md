# rotor

Ticket board and dispatcher for coding agents running in [herdr](https://herdr.dev). One Go binary:
a Bubble Tea board plus a CLI that cuts worktrees, starts workers in herdr terminals, grades their
output, and moves tickets from ready to done.

Status: usable, early. rotor runs its own tickets; expect rough edges.

## Usage

```sh
rotor init                         # Set up this repository for rotor
rotor doctor                       # Check that rotor can run here
rotor                              # Ticket board and dispatcher for coding agents running in herdr
rotor ticket ls                    # List tickets
rotor ticket show <id>             # Print one ticket
rotor ticket log <id>              # Print a ticket's event log
rotor ticket ready <id>            # Mark a draft ticket ready for dispatch
rotor ticket answer <id> <answer>  # Answer a worker's question, resume the ticket and relay the answer to the worker
rotor ticket retry <id>            # Send a failed ticket back to ready, resetting its attempts
rotor ticket fail <id>             # Mark a ticket failed
rotor ticket merge <id>            # Accept a review ticket: merge its branch into the default branch in the main checkout (merge_policy local)
```

## Development

The toolchain is a nix flake. [direnv](https://direnv.net/) loads it through `.envrc`; otherwise run
`nix develop` (or one-shot: `nix develop -c just <recipe>`).

```sh
just                # list recipes
just lint           # run every linter (what CI runs)
just install-hooks  # install the prek git hooks
```

Generated from <https://github.com/Charg/template>. Pull template updates with `copier update`.
