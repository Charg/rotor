# Issue tracker: Local Markdown (rotor format)

Issues and specs live outside the repository, in the jobs directory of the project's data
directory: `$XDG_DATA_HOME/rotor/projects/<project>/jobs/` (else
`~/.local/share/rotor/projects/<project>/jobs/`, on macOS too). `rotor init` sets `$ROTOR_JOBS` to
it in the mgmt and planner terminals; rotor's state lives beside it in `state/`. `<project>` is
`rotor.toml`'s `project`, or `$ROTOR_PROJECT` when set (a second clone of the same project needs
its own). Projects that kept them in the main checkout's `.scratch/` and `.rotor/` move them with
`rotor migrate`.

- One job per directory: `$ROTOR_JOBS/<job-slug>-<NNNNN>/`, with `spec.md` and `issues/<NN>-<slug>.md`.
- Create a job with `rotor job new --kind <kind> --slug <slug>`: it allocates `<NNNNN>` (one more
  than the highest existing serial, or `00001`) under rotor's lock and writes a draft `spec.md`
  skeleton. Never pick a serial by hand: a goal director may be creating jobs at the same time.
- A job is the unit of work. Its `spec.md` may carry YAML frontmatter (`status`, `blocked_by`,
  `merges_after`, `kind`, `touches`, `repo`, `refs`, `closes`, and fields rotor maintains: `attempts`, `worker`, `branch`, `worktree`, `pr`). A spec
  without frontmatter is `done` when all its tickets are, else `draft`.
- `blocked_by` and `merges_after` list other jobs' serials (`["00012"]`). A job `blocked_by`
  another isn't dispatched until that one is done (its PR merged), or, when it is superseded
  (`rotor job supersede <NNNNN> --by <serials>`, from failed), until all the jobs replacing it
  are. Name the replacements, not a superseded job, in a new `blocked_by`. A job that `merges_after`
  another is dispatched, worked, graded, reviewed and opened as a PR beside it, but doesn't merge
  until it is done: while it waits its PR's failing checks are neither rerun nor sent back,
  auto-merge stays off, a local accept is refused and it doesn't stall. Use `merges_after` when
  the change can be written and reviewed before the other merges but its checks may fail until
  then (a repo that consumes another's module). rotor refuses to ready a job whose
  `merges_after` names itself, a job that doesn't exist or one also in its `blocked_by`, or
  makes a cycle through `blocked_by` and `merges_after` together.
- `repo` names the repository the job works in, in a project of several repos (listed in
  `$XDG_CONFIG_HOME/rotor/projects/<project>/project.toml`): one of the project's repo names.
  Without it the job is the primary repo's (the first listed). rotor refuses to ready a job naming a repo the project doesn't have. The job's
  worktree, branch, PR, merge policy, verify commands and reviewers are that repo's; its touches
  are paths in that repo and overlap only jobs in the same repo.
- `refs` and `closes` tie the job to issues in an external tracker (Jira, Linear, GitHub): each a
  list of keys (`["LIN-123"]`) or full `http(s)` URLs. `closes` lists the issues the job
  finishes and `refs` those it only relates to; one issue split across several jobs is `refs` on
  all but the last job and `closes` on it. They are references only: rotor never calls the
  tracker, it puts them where the tracker's own GitHub integration looks. A bare key is allowed only
  when the project's `[tracker]` setting (whole-project: `project.toml`, else `rotor.toml`) gives
  its pattern and URL (`key = '[A-Z][A-Z0-9]+-\d+'`, `url = "https://linear.app/acme/issue/{key}"`);
  without it only URLs are accepted. rotor refuses to ready a job with an entry that is neither a
  URL nor a whole match of the key pattern, or one listed twice across both fields. The job's
  branch names its first `closes` key, else its first `refs` key (`rotor/00068-LIN-123-oauth`;
  never a URL, and a branch already recorded on the spec doesn't change), and its PR body gets a
  `## Tracker` section with `Fixes <ref>` per `closes` entry and `Refs <ref>` per `refs` entry.
  The PR title, and so the merge commit, is unchanged.
- `kind` chooses the job's playbook. It is `feature` (the default; a spec without `kind` is a
  feature), `bug`, `chore`, `spike` or `inbox` (the concern inbox, below):

  | kind | default `type` | tickets | spec must have | graded |
  |---|---|---|---|---|
  | `feature` | `feat` | at least one | | ticket by ticket |
  | `bug` | `fix` | optional | `## Reproduction` | as a whole |
  | `chore` | `chore` | optional | `touches` when it has no tickets | by verify alone, no grader agent |
  | `spike` | (no PR) | none | `## Questions` | as a whole; delivers a report, not a PR |
  | `inbox` | | never dispatched | | |

- A `bug` is something broken that a test can show. Its spec's `## Reproduction` gives the steps,
  the expected and actual behaviour, and where it shows up; rotor refuses to ready a bug without
  it. Its worker commits a failing regression test on its own, then the fix, and writes the root
  cause in its result. One grader checks the test fails without the fix and passes with it, and
  judges the root cause and the fix's scope.
- A `chore` is mechanical work that changes no behaviour: a dependency bump, a rename, a lint
  cleanup, a CI tweak. Its worker stays inside `touches` and raises any behaviour change it finds
  it needs as a concern instead of making it. No agent grades a chore: rotor runs the `verify`
  commands in its worktree and checks the branch's changed files against its `touches` (its
  tickets', or its spec's when it has none). A failing command sends it back to the worker; files
  outside `touches` are only a warning. rotor refuses to ready a chore with no tickets and no spec
  `touches`.
- A `spike` is a question to answer, not a change to make: "can we do X?", "why is Y slow?",
  "which of A or B?". Its spec's `## Questions` lists the questions; it has no tickets, and rotor
  refuses to ready one without the section or with ticket files. Its worker answers each question
  with evidence (code references, command output, measurements, prototype commits), writes the
  report to its result file, opening with a `## Conclusion`, and writes each recommended follow-up
  as a proposal: a spec-shaped file without tickets, `P<n>-<slug>.md` in `$ROTOR_PROPOSALS`
  (frontmatter `kind`, `title`, `touches`, `repo`, `after`), which `rotor job submit` checks.
  Zero proposals is fine when the conclusion says why; by-catch outside its questions is still a
  concern. One grader checks every question is answered with evidence and every recommended
  follow-up has a grounded proposal. A satisfied spike goes from grading straight to done,
  never through merging or a PR: rotor copies the result to `report.md` in the spike's directory,
  the files its branch changed to `prototypes/<repo path>` and its proposals to `proposals/`
  (each `status: open`) beside it, and the reap deletes its branch. A done spike with open
  proposals waits under Needs you until they are triaged with the planner (`rotor proposal ls`,
  `draft`, `close`, `reopen`; a triage session is `rotor job shape` on the spike): each is drafted
  into a job, closed into jobs written by hand (`--jobs`, recorded as the job's `origin`) or closed
  `"won't do: <reason>"`. Anything meant to land in the repository
  (an ADR, docs) is a feature, not a spike.
- A job's PR title and merge commit are a conventional commit, `<type>(<job-slug>)[!]:
  <title>`, where `<title>` is the spec's `# ` heading without its `<job-slug>-<NNNNN> - `
  prefix. Two optional spec fields choose it: `type` (`feat`, `fix`, `docs`, `chore`, `refactor`,
  `ci`, `test` or `perf`; default per kind, `feat` for a feature, `fix` for a bug and `chore` for a chore) and `breaking` (`true` adds the `!`). They decide the
  release a merged job makes, so set them when the job is written.
- Tickets are the job's checklist. Their YAML frontmatter is `title`, `status` (`draft`, `ready`
  or `done`), `blocked_by` (an ordering hint within the job) and `touches`.
- `touches` lists, as globs, the paths the work may change. A job's touches are its tickets'
  touches. A job with no tickets (a `bug` or `chore`) declares them in its spec's frontmatter
  instead: `touches: ["go.mod", "go.sum"]`. rotor checks a chore's changes against them and holds
  back a job whose touches overlap a running one's; a ticketless job without them overlaps
  nothing. rotor refuses to ready a job that has both tickets and spec `touches` (they belong
  on the tickets), and a ticketless chore without spec `touches`. A ticketless bug may omit them.
- New jobs and tickets start as `status: draft`. The planner readies a job as soon as it
  is written, unless the human asks for it to stay a draft; readying a job readies its draft
  tickets.
- The worker dispatched on a job makes one commit per ticket, with a `Rotor-Ticket:
  <NNNNN>/<NN>` trailer, and checks the ticket off with `rotor ticket done <NN>`. A job with
  no tickets (a kind whose tickets are optional, such as `bug` or `chore`) is readied alone; its worker
  commits with the bare-serial trailer `Rotor-Ticket: <NNNNN>` and submits without
  `rotor ticket done`. `rotor job submit` refuses until such a commit is on the branch. A spike
  needs no trailer commit: its worker submits once its report is in the result file.
- Concerns raised outside a job's scope go into the concern inbox: a standing job with slug
  `inbox` and `kind: inbox` in its frontmatter, never readied or dispatched. Its tickets are
  `draft` until they are grouped into real jobs.
- Change state only through `rotor job ...` and `rotor ticket ...`.
