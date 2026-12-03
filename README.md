# rotor

Ticket board and dispatcher for coding agents running in [herdr](https://herdr.dev). One Go binary:
a Bubble Tea board plus a CLI that cuts worktrees, starts workers in herdr terminals, grades their
output, and moves tickets from ready to done.

Status: design.

## Development

The toolchain is a nix flake. [direnv](https://direnv.net/) loads it through `.envrc`; otherwise run
`nix develop` (or one-shot: `nix develop -c just <recipe>`).

```sh
just                # list recipes
just lint           # run every linter (what CI runs)
just install-hooks  # install the prek git hooks
```

Generated from <https://github.com/Charg/template>. Pull template updates with `copier update`.
