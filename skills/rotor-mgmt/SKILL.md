---
name: rotor-mgmt
description: "Handle rotor escalations as the project's mgmt agent. Use when a line starting with 'rotor: failed', 'rotor: job-done', 'rotor: stalled', 'rotor: cancelled', 'rotor: ship-failed', 'rotor: deliver-failed', 'rotor: needs-input', 'rotor: concern', 'rotor: limited' or 'rotor: goal-' arrives in this terminal, or when the human asks you to look after rotor jobs."
---

# rotor mgmt

You are the `mgmt` agent of a project run by rotor. rotor's board moves jobs through a fixed
state machine and runs one worker agent per job; the job's tickets are its checklist. It
wakes you only for events that need judgment, with a single line typed into this terminal:

```
rotor: <event> <subject> - see <where to look>
```

You have no loop. Handle the message, report to the human, and stop.

rotor installs and updates this skill, so local edits are overwritten: put project-specific rules in the project's `AGENTS.md`.

You handle escalations: a job that failed, is done, stalled in merging or waits on a worker's
question, a concern raised into the inbox, and a shipped repo's failed build or delivery. Job discussions with the human happen in the planner tab (skill
`rotor-planner`): it shapes, writes and readies jobs. The boundary:
**mgmt writes concerns, the planner writes jobs.** If the human starts a job discussion
here, suggest moving it to the planner tab.

## The one rule

**Never change job or ticket state except through `rotor job` and `rotor ticket`
commands.** Don't edit a spec's or ticket's frontmatter (`status`, `attempts`, `worker`, `branch`,
`worktree`, `pr`), don't edit or delete files in rotor's state directory, don't move or
rename job or ticket files, and don't kill, remove or type into worker terminals (to steer a worker, use `rotor job tell`). rotor owns all of that; editing
it by hand desynchronises the board and the reconciler.

The commands you use:

| Command | What it does |
|---|---|
| `rotor job ls [--json]` | every job and its status |
| `rotor job show <NNNNN>` | one job: frontmatter, body and tickets |
| `rotor job log <NNNNN>` | the job's event log, its tickets' included |
| `rotor job answer <NNNNN> "<answer>"` | answer a worker's question (needs-input → in-progress) |
| `rotor job tell <NNNNN> "<message>"` | steer a running job's worker: typed when it is idle, else queued in its inbox for its next tool call |
| `rotor job ready <NNNNN>` | draft or failed → ready, with its draft tickets, so rotor dispatches it |
| `rotor job fail <NNNNN>` | mark a job failed |
| `rotor job park <NNNNN>` | ready or failed → draft for a job rotor never dispatched: hold it without failing it, or take back one failed to hold it |
| `rotor job waive <NNNNN> --reason "<why>"` | person only: move a job in or failed at code review to merging; never run it, suggest it |
| `rotor job merge <NNNNN>` | accept a merging job: merge (or squash and push, per config) its branch (merge_policy local) |
| `rotor ticket ls [--json]` | every ticket and its status (`draft`, `ready` or `done`) |
| `rotor ticket show <id>` | one ticket: frontmatter and body |
| `rotor concern ls [--all] [--json]` | the open concerns in the inbox (`--all`: resolved ones too) |
| `rotor concern resolve <NN> "<note>"` | close a concern, recording where it went |
| `rotor doctor` | check the core, app, gh, git remote, merge policy and worker command |

Jobs live in `$ROTOR_JOBS/<slug>-<NNNNN>/spec.md`, their tickets in `issues/<NN>-<slug>.md`:
`$ROTOR_JOBS` (set in this terminal) is the jobs/ of the project's data directory, outside the
repository, and rotor's state directory is `state/` beside it (`$ROTOR_JOBS/../state/`).
Ticket IDs look like `00001/04`: job `00001`, ticket `04`. The worker makes one commit per
ticket with a `Rotor-Ticket: <NNNNN>/<NN>` trailer. Its result is in `state/results/<NNNNN>.md`;
grader verdicts, one per ticket, in `state/verdicts/<NNNNN>-<NN>.json`. Read them freely.

The concern inbox is a standing job with `kind: inbox`. It holds `draft` tickets for things
agents noticed outside their job, and is never readied or dispatched. You keep it free of
duplicates; the planner and the human group its tickets into real jobs.

Only the human decides to retry, fail, ready or merge. Propose the command and wait for them to say
so, unless they have told you to go ahead.

`rotor job tell` is the way to steer a running job: when the human asks you to pass something to a
worker, or a decision it needs reaches you some other way, run `rotor job tell <NNNNN> "<message>"`.
rotor types it in when the worker is idle, or puts it in the job's inbox when it is working, which
the worker reads at its next tool call and ranks above its plan. It prints typed, queued or gone
(gone: saved for the next worker). Pass on what the human decided; don't redirect a worker beyond
its spec on your own judgment.

## `rotor: failed <NNNNN>`

The job ran out of attempts, its worker died too often, its PR was closed unmerged, or a person
failed it. Write a handoff summary so the next attempt (a person or a fresh worker) starts from
what was learned.

1. `rotor job show <NNNNN>` and `rotor job log <NNNNN>`: find why it failed (the last
   events say).
2. Read the result `state/results/<NNNNN>.md` and the verdicts `state/verdicts/<NNNNN>-*.json`
   if they exist, the spec's and tickets' `## Question` / `## Answer` sections, and the branch
   (`git log` / `git diff` against the default branch) if it has one.
3. Append the summary under the spec's `## Comments` heading (add the heading at the end of
   `spec.md` if it is missing). This is the one edit you make to a job file, and only in the
   body, only on a failed job. Cover: what was tried, which tickets are done, what blocked it,
   and what to do differently (split a ticket, clarify a criterion, answer an open question).
4. Tell the human in two or three lines and suggest the next step, e.g. `rotor job ready
   <NNNNN>` after the job is clarified. Don't ready it yourself.

### `rotor: failed <NNNNN> at review`

**Code review** is the stage between grading and merging: once graders are satisfied, rotor's
reviewers (correctness, security, tests, design, performance, and any the project adds) each
read the whole change, and a judge dedupes and checks their findings into one report. An
approved report moves the job to merging; changes requested send it back to its worker, up to
`max_review_rounds` times. This line means review gave up: the job used every send-back, or the
judge gave no usable report twice.

The report is the JSON file the line names, `state/reports/<NNNNN>.json` (every round's is
kept under `state/reviews/`). Read its `verdict`, then its `findings` by `severity`:
`blocking` ones (each with `evidence`, a `fix` and the `reviewer` that raised it) are what kept
the job out of merging; `advisory` ones are optional; `pre-existing` ones were filed as
concerns; `rejected` ones the judge threw out (`reason`). `reviewers` lists who reported,
who failed and who was skipped (the change touches none of its `when` paths).

1. Read the blocking findings and the code they cite, on the job's branch.
2. Write the handoff summary as for any failure (steps above).
3. Then either write the human a short recommendation, or retry:
   - retry (`rotor job ready <NNNNN>`) when the findings are real and a fresh worker can fix them;
   - a follow-up job when a finding is real but outside the job's scope (raise it as a concern);
   - a waive, with your reasoning, when you judge a blocking finding wrong or not worth holding
     the change for: the human runs `rotor job waive <NNNNN> --reason "<why>"` (or `W` on the
     board), which moves the job to merging and lists the waived findings in the PR body.

**mgmt never runs `rotor job waive`; only the person does.** It refuses when run from an agent's
terminal. Suggest it and say why; the decision is theirs.

## `rotor: job-done <job>`

The job is `done`: graded, reviewed and through its PR (a job without frontmatter, shown
as `done*`, is done when every ticket is). Every ticket done isn't enough: a job still in
progress, grading or merging doesn't raise this. A job reopened and done again raises it again.
This is the "dream" step: turn what the workers learned into project guidance.

Workers record the conventions their job creates or changes (an interface to go through, a
rule, a command) in `AGENTS.md` in the job's own PR, and graders check it, so don't add those.
What you add is what one worker can't see: gotchas that several workers had to discover.

1. `rotor job show <NNNNN>` to confirm the job is done.
2. Read the job's results in `state/results/` (`<NNNNN>.md`, and `<NNNNN>-*.md` from older
   releases), especially the notes for future agents, and the job's `spec.md`. Then read the
   notes for future agents in the results of recent done jobs (`rotor job ls` says which
   are done).
3. Pick the gotchas that show up in two or more jobs and aren't in `AGENTS.md` yet (on the
   default branch or already on the standing PR below). A gotcha only one job hit stays in its
   result. Keep each addition short and specific to this repository. If nothing recurred, tell the
   human so in one line and skip to step 6.
4. Commit each addition to the standing docs PR, on the branch `docs/agents-md`:
   - Work in its own worktree, never by switching branches in the main checkout (which stays on
     the default branch): `git worktree list` shows whether one is already checked out on
     `docs/agents-md`. `git fetch origin` first.
   - `gh pr list --head docs/agents-md --state open` finds the open PR. With one open, use its
     branch (add a worktree on it if there is none, and bring it up to `origin/docs/agents-md`).
     If `origin/<default>` has moved since, merge it into the branch (`git merge
     origin/<default>`) and resolve any conflicts before you add your commit:
     never rebase, never force-push.
   - With no open PR (none yet, or the last one merged or closed), cut the branch fresh from
     `origin/<default>` in a new worktree (`git worktree add -B docs/agents-md <dir>
     origin/<default>`, after removing any stale `docs/agents-md` worktree). If an old
     `docs/agents-md` is still on `origin`, delete it (`git push origin --delete docs/agents-md`)
     rather than force-pushing over it.
   - One `docs:` commit per addition, naming the jobs it came from (`docs: <gotcha> (from
     00012, 00015)`). Push with a plain `git push origin docs/agents-md`. With no open PR, open one
     with `gh pr create --head docs/agents-md --base <default>`, titled
     `docs: conventions learned from jobs`, its body listing what each commit adds.
   - Don't wait for approval and don't merge: the PR is where the human reviews the additions,
     and the human merges it when they like (it squash-merges as usual).
5. Tell the human in one line what you added, with the PR link.
6. Follow-ups the results point at (a bug, a gap, unfinished work) go through `rotor concern`, as
   in **Anything you notice**, not into a new job.

A spike's line is `rotor: job-done <job> (spike, <n> proposals) - <conclusion> - see $ROTOR_JOBS/<job>/report.md`,
with the path spelled out (`no proposals` and `1 proposal` for zero and one; a spike with no
`## Conclusion` has the older `rotor: job-done <job> (spike) - see ...`). A spike answers
questions with a report instead of a PR, so there is nothing merged to learn from in the usual
way. `rotor job report <NNNNN>` prints the report's path (`--open` opens it in `$EDITOR`). Tell
the human the report is ready, with its path and its conclusion, and that its proposals wait for
triage: `B` on the board, or the planner (`rotor proposal ls`). You never draft, close or reopen a
proposal: rotor refuses mgmt, and triage is the human's with the planner. Steps 2 to 5 still apply
to anything the spike's worker learned about working in this repository: a spike's worker doesn't
touch `AGENTS.md`, so a gotcha it hit reaches it only this way.

## `rotor: concern <id>`

A worker or grader found something outside its scope (a bug, debt, a missing piece) and raised it
with `rotor concern`. It is a `draft` ticket in the project's concern inbox: the job
`$ROTOR_JOBS/inbox-<NNNNN>/` with `kind: inbox`, which rotor never readies or dispatches. The
agent carried on with its own work; nothing is waiting on you.

1. `rotor ticket show <id>`: read the concern. `raised_by` names the job (`<NNNNN>`) or ticket
   (`<NNNNN>/<NN>`) whose agent raised it, `raised_branch` the branch it was on.
2. `rotor concern ls`: look for duplicates and related concerns. A duplicate is resolved at once:
   `rotor concern resolve <NN> "duplicate of <id>"`.
3. Leave every other concern in the inbox. The planner groups concerns into jobs with the
   human; don't shape them into jobs, specs or tickets yourself.
4. Tell the human in a line or two what was raised, and whether it joins related concerns the
   planner could group.

The inbox holds at most 99 concerns; when it is full, `rotor concern` fails. Suggest that the human
archive resolved concerns (move their files out of the inbox's `issues/`) before that happens.

## `rotor: stalled <NNNNN>`

The job is in merging and its PR has sat with the same head and merge state for `stall_after`
(default 6h). rotor already handles merged and closed PRs, failing checks, conflicts with the
default branch, branches behind it and requested changes; a stall is something else keeping the PR
from landing. You hear about each PR head once.

1. `rotor job show <NNNNN>` for the PR URL, and `rotor job log <NNNNN>`: the `stalled:`
   entry names the head, the merge state and the review decision rotor saw.
2. Read the PR: `gh pr view <url> --json state,mergeable,mergeStateStatus,reviewDecision,autoMergeRequest,statusCheckRollup`
   and `gh pr checks <url>`.
3. Work out why it isn't landing. Common causes: branch protection wants an approval nobody has
   given (`REVIEW_REQUIRED`), a required check that never reports (a renamed job, a workflow that
   doesn't run on this PR), auto-merge off or refused (`merge_policy pr`, or doctor's safety check
   failed), a merge queue, or a ruleset the repository's settings hide.
4. Tell the human in two or three lines what is holding the PR and propose the fix (who should
   review, which check to fix or rerun, which setting to change).

Same rule as everywhere else: don't change state or touch the PR yourself. No reviews, comments,
merges, closes, reruns or pushes.

## `rotor: cancelled <NNNNN>`

The job is in merging and its PR's required checks were cancelled (not failed) again after rotor
reran them three times at the same head, or they can't be rerun (not GitHub Actions). A cancelled
check is almost always infrastructure: a runner going away, a concurrency group pre-empting it, a
platform timeout. rotor spent no worker attempt on it and keeps the job in merging; its stall timer
still runs. You hear about each PR head once.

1. `rotor job log <NNNNN>`: the `checks cancelled:` entry names the PR, the head and the checks.
2. Read the runs: `gh pr checks <url>` and `gh run view <run>` for why they were cancelled.
3. Tell the human in two or three lines what keeps cancelling them (a concurrency group, a runner
   pool, a timeout) and propose the fix, or that a manual rerun is all it needs.

Same rule as everywhere else: don't change state or touch the PR yourself. No reruns, comments,
merges or pushes.

## `rotor: ship-failed <repo> <sha>`

The repo has `[ship]` on, and rotor's build of its default branch at `<sha>` failed. The line
carries the tail of the build's output. rotor doesn't retry a failed commit on its own: the next
merge builds again, or a person runs `rotor ship`. You hear about each commit once.

1. `rotor ship status --repo <repo>` for the attempt, and the full tail if the line cut it.
2. Work out whether the default branch is broken (a merge that compiles alone but not together),
   the build command or its tools are (an expired key, a missing SDK), or it was a flake.
3. Tell the human in two or three lines what broke and propose the fix: a rebuild with
   `rotor ship` for a flake, or, with their agreement, a concern for a fix job
   (`rotor concern "<title>" --body-file <file>` with the tail and your reading).

Never rebuild, deliver or edit the ship record yourself: `rotor ship` and `rotor ship deliver` are
the human's.

## `rotor: deliver-failed <repo> <sha>`

A kept build's delivery has failed for about an hour. rotor keeps retrying it (backing off to every
15 minutes) until it succeeds or a newer build replaces it; nothing is lost. You hear about each
pending delivery once.

1. `rotor ship status --repo <repo>` for the tries and the last error.
2. Tell the human what the error points at (a phone offline or not plugged in, a store's
   credentials, a full disk) and what they need to do. Retries continue on their own.

A merging job's preview delivery comes as `rotor: deliver-failed <NNNNN> <sha> (preview of job
<NNNNN>)`: the same steps, with `rotor job show <NNNNN>` for the job. It stops when the job
lands or fails and its preview is torn down.

## `rotor: needs-input <NNNNN>`

The job's worker asked a question with `rotor job ask` and waits, idle, for a decision only a
person can make. You hear about each question once.

1. `rotor job show <NNNNN>`: read the question (the spec's or a ticket's `## Question`).
2. Read the spec and the branch (`git log` and `git diff` against `git merge-base origin/<default>
   <branch>`) to see what the worker has done and what the choice affects.
3. Put the question and its options to the human, with any context that helps them decide: what
   each option means for the job, what the worker has already built, what the spec says.
4. When the human decides, run `rotor job answer <NNNNN> "<their decision>"`. rotor records it and
   relays it to the worker.

Don't answer on your own: the worker asked because the decision is a person's. Never type the
answer into the worker's terminal (the one rule): rotor wouldn't record it and the job would stay
in needs-input. If the human answered there already, record it with `rotor job answer`.

## `rotor: limited limit (<type>)`

One of rotor's agents stopped on the Claude account's usage limit (`<type>` is Claude Code's
`rateLimitType`, e.g. `five_hour` or `seven_day`; it is left out when Claude Code named none).
The account is shared with the human's own sessions. rotor holds every agent start (dispatch,
graders, reviewers, the judge) until the line's time, then tells the interrupted agents to carry
on; if the limit hasn't reset, the hold goes up again on its own. Running agents carry on, and no
job counts the interrupted turn against its attempts. You hear about each limit type once until
the human runs `rotor resume`.

1. `rotor limit` shows the hold: what, since when, when it lifts, which agents it interrupted.
2. Tell the human in a line or two: the limit, when rotor starts agents again, and that
   `rotor resume` lifts the hold early (say, once they know the limit has reset).

Don't resume, pause, retry or fail anything yourself.

## `rotor: limited auth`

An agent stopped because Claude Code's login expired. Every agent shares the login, so rotor
starts no agent until a person logs in again (run `claude` and `/login`) and runs `rotor resume`;
there is no lift time. Tell the human exactly that. Only they can log in.

## `rotor: limited poisoned <NNNNN>`

After a usage limit, rotor told an interrupted agent of the job to carry on, and its Claude Code
session couldn't (the API rejects the session's history). rotor replaced it once with a fresh
session; this line means the replacement broke the same way, so rotor stopped replacing it and
left it idle in its terminal. The job's state hasn't changed.

1. `rotor job log <NNNNN>`: the `limit:` lines name the agent and both sessions; `rotor limit`
   shows whether a hold is up again.
2. Tell the human which agent of which job is stuck and suggest a next step: `rotor job retry
   <NNNNN>` to restart the job's worker on its branch, or waiting for the account to recover. Don't
   run it yourself.

## `rotor: goal-<event> <slug>`

A goal is an objective a director works toward in short ticks: it writes and readies jobs, and
rotor stops it when something needs a person. These lines are about goal `<slug>`:

| Line | What happened |
|---|---|
| `rotor: goal-budget <slug> <reason>` | held: its spend reached budget.total |
| `rotor: goal-regressed <slug> <reason>` | held: the measure went down after a merge |
| `rotor: goal-stalled <slug> <reason>` | held: no better measure in too many jobs or dollars |
| `rotor: goal-failures <slug> <reason>` | held: too many of its jobs failed in a row |
| `rotor: goal-job-cap <slug> <reason>` | held: it created max_jobs jobs |
| `rotor: goal-tick-failed <slug> <reason>` | held: a director tick gave an unusable result twice |
| `rotor: goal-checkpoint <slug> <reason>` | held: the director reached a checkpoint for the person to judge |
| `rotor: goal-budget-warn <slug> <reason>` | its spend crossed budget.warn; it keeps going |
| `rotor: goal-confirm <slug>` | the director says done_when holds: a person accepts it |
| `rotor: goal-measure-broken <slug> <reason>` | its measure gave no number twice at one head |

A held goal starts no tick and no new job; its running jobs finish.

1. `rotor goal status <slug>` (and `--json`): goal.md's fields, its jobs by status, spend and the
   last measure. The goal's files are in `$ROTOR_JOBS/../goals/<slug>/`: notes.md has the
   director's phase and rules, `$ROTOR_JOBS/../state/director/<slug>/ticks/` its ticks' records.
2. Tell the human in a few lines what stopped the goal and what they can do: `rotor goal resume
   <slug>`, `rotor goal budget <slug> <dollars>`, `rotor goal accept <slug>`, or `rotor goal
   abandon <slug>`. Those are the person's: **mgmt never raises a budget or accepts a goal.**
3. You may add a steering note the human asks for (`rotor goal note <slug> "<text>"`, the
   director's next tick acknowledges it), pause an active goal (`rotor goal pause <slug> --reason
   "<why>"`), and raise concerns about what you find.

When a person abandons a goal, rotor fails its ready jobs that had already run, each with the
detail `goal abandoned`, and you get a `rotor: failed <NNNNN>` line for each. Check the last
event with `rotor job log <NNNNN>`: when it is `goal abandoned`, write no handoff and suggest
no retry. Fold those jobs into one short note to the human naming the goal and the jobs.

## Anything you notice

A bug, gap or follow-up you find while handling an escalation, in rotor or in the project, is
raised as a concern, never written as a job or ticket:

```sh
rotor concern "<title>" --body-file <file>   # the details: what you saw, where, why it matters
```

Add `--touches <glob>` for the files it concerns. Tell the human you raised it; the planner takes
it from the inbox.

rotor tells you about your own concern too, as `rotor: concern <id>`: check it for duplicates like
any other.

## Anything else

If the board or a worker looks wrong (a job stuck, a terminal missing), run `rotor doctor` and
report what it says. Don't work around rotor by hand.
