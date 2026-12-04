# Issue tracker: Local Markdown (rotor format)

Issues and specs live in `.scratch/` (gitignored) in the main checkout.

- One feature per directory: `.scratch/<feature-slug>-<NNNNN>/`, with `spec.md` and `issues/<NN>-<slug>.md`.
- Allocate `<NNNNN>` as one more than the highest existing serial: `ls -d .scratch/*-[0-9][0-9][0-9][0-9][0-9] 2>/dev/null | sed 's/.*-//' | sort -n | tail -1`, or `00001`.
- A feature is the unit of work. Its `spec.md` may carry YAML frontmatter (`status`, `blocked_by`,
  `kind`, and fields rotor maintains: `attempts`, `worker`, `branch`, `worktree`, `pr`). A spec
  without frontmatter is `done` when all its tickets are, else `draft`.
- `kind` is `feature` (the default; a spec without `kind` is a feature) or `inbox` (the concern
  inbox, below).
- A feature's PR title and merge commit are a conventional commit, `<type>[!](<feature-slug>):
  <title>`, where `<title>` is the spec's `# ` heading without its `<feature-slug>-<NNNNN> - `
  prefix. Two optional spec fields choose it: `type` (`feat`, `fix`, `docs`, `chore`, `refactor`,
  `ci`, `test` or `perf`; default `feat`) and `breaking` (`true` adds the `!`). They decide the
  release a merged feature makes, so set them when the feature is written.
- Tickets are the feature's checklist. Their YAML frontmatter is `title`, `status` (`draft`, `ready`
  or `done`), `blocked_by` (an ordering hint within the feature) and `touches`.
- New features and tickets start as `status: draft`. A human readies a feature, which readies its
  draft tickets.
- The worker dispatched on a feature makes one commit per ticket, with a `Rotor-Ticket:
  <NNNNN>/<NN>` trailer, and checks the ticket off with `rotor ticket done <NN>`.
- Concerns raised outside a feature's scope go into the concern inbox: a standing feature with slug
  `inbox` and `kind: inbox` in its frontmatter, never readied or dispatched. Its tickets are
  `draft` until they are grouped into real features.
- Change state only through `rotor feature ...` and `rotor ticket ...`.
