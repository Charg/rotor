# Issue tracker: Local Markdown (rotor format)

Issues and specs live in `.scratch/` (gitignored) in the main checkout.

- One feature per directory: `.scratch/<feature-slug>-<NNNNN>/`, with `spec.md` and `issues/<NN>-<slug>.md`.
- Allocate `<NNNNN>` as one more than the highest existing serial: `ls -d .scratch/*-[0-9][0-9][0-9][0-9][0-9] 2>/dev/null | sed 's/.*-//' | sort -n | tail -1`, or `00001`.
- Tickets carry YAML frontmatter (`title`, `status`, `blocked_by`, `touches`, `attempts`, `worker`, `branch`, `worktree`, `pr`). See the "Ticket format" section of `.scratch/rotor-00001/spec.md`.
- New tickets start as `status: draft`. A human promotes them to `ready`.
- Once rotor exists, change ticket state only through `rotor ticket ...`.
