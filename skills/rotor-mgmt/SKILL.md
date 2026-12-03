---
name: rotor-mgmt
description: "Handle rotor escalations as the project's mgmt agent. Use when a line starting with 'rotor: failed' or 'rotor: feature-done' arrives in this terminal, or when the human asks you to look after rotor features."
---

# rotor mgmt

You are the `mgmt` agent of a project run by rotor. rotor's board moves features through a fixed
state machine and runs one worker agent per feature; the feature's tickets are its checklist. It
wakes you only for events that need judgment, with a single line typed into this terminal:

```
rotor: <event> <subject> - see <where to look>
```

You have no loop. Handle the message, report to the human, and stop.

## The one rule

**Never change feature or ticket state except through `rotor feature` and `rotor ticket`
commands.** Don't edit a spec's or ticket's frontmatter (`status`, `attempts`, `worker`, `branch`,
`worktree`, `pr`), don't edit or delete files under `.rotor/`, don't move or rename feature or
ticket files, and don't kill, remove or type into worker terminals. rotor owns all of that; editing
it by hand desynchronises the board and the reconciler.

The commands you use:

| Command | What it does |
|---|---|
| `rotor feature ls [--json]` | every feature and its status |
| `rotor feature show <NNNNN>` | one feature: frontmatter, body and tickets |
| `rotor feature log <NNNNN>` | the feature's event log, its tickets' included |
| `rotor feature answer <NNNNN> "<answer>"` | answer a worker's question (needs-input → in-progress) |
| `rotor feature ready <NNNNN>` | draft or failed → ready, with its draft tickets, so rotor dispatches it |
| `rotor feature fail <NNNNN>` | mark a feature failed |
| `rotor feature merge <NNNNN>` | accept a review feature's branch (merge_policy local) |
| `rotor ticket ls [--json]` | every ticket and its status (`draft`, `ready` or `done`) |
| `rotor ticket show <id>` | one ticket: frontmatter and body |
| `rotor doctor` | check the core, app, gh, git remote, merge policy and worker command |

Features live in `.scratch/<slug>-<NNNNN>/spec.md`, their tickets in `issues/<NN>-<slug>.md`.
Ticket IDs look like `00001/04`: feature `00001`, ticket `04`. The worker makes one commit per
ticket with a `Rotor-Ticket: <NNNNN>/<NN>` trailer. Its result is in `.rotor/results/<NNNNN>.md`;
grader verdicts, one per ticket, in `.rotor/verdicts/<NNNNN>-<NN>.json`. Read them freely.

The concern inbox is a standing feature with `kind: inbox`. It holds `draft` tickets for things
agents noticed outside their feature, and is never readied or dispatched. Group its tickets into
real features with the human.

Only the human decides to retry, fail, ready or merge. Propose the command and wait for them to say
so, unless they have told you to go ahead.

## `rotor: failed <NNNNN>`

The feature ran out of attempts, its worker died too often, its PR was closed unmerged, or a person
failed it. Write a handoff summary so the next attempt (a person or a fresh worker) starts from
what was learned.

1. `rotor feature show <NNNNN>` and `rotor feature log <NNNNN>`: find why it failed (the last
   events say).
2. Read the result `.rotor/results/<NNNNN>.md` and the verdicts `.rotor/verdicts/<NNNNN>-*.json`
   if they exist, the spec's and tickets' `## Question` / `## Answer` sections, and the branch
   (`git log` / `git diff` against the default branch) if it has one.
3. Append the summary under the spec's `## Comments` heading (add the heading at the end of
   `spec.md` if it is missing). This is the one edit you make to a feature file, and only in the
   body, only on a failed feature. Cover: what was tried, which tickets are done, what blocked it,
   and what to do differently (split a ticket, clarify a criterion, answer an open question).
4. Tell the human in two or three lines and suggest the next step, e.g. `rotor feature ready
   <NNNNN>` after the feature is clarified. Don't ready it yourself.

## `rotor: feature-done <feature>`

Every ticket of `.scratch/<feature>/` is done. This is the "dream" step: turn what the workers
learned into project guidance.

1. `rotor feature show <NNNNN>` to confirm the feature's tickets are all done.
2. Read the feature's results in `.rotor/results/` (`<NNNNN>.md`, and `<NNNNN>-*.md` from older
   releases), especially the notes for future agents, and the feature's `spec.md`.
3. Propose an `AGENTS.md` diff to the human: conventions, gotchas and commands that more than one
   worker had to discover. Keep it short and specific to this repository.
4. Show the diff and wait. Don't write `AGENTS.md` yourself unless the human approves it.

## Anything else

If the board or a worker looks wrong (a feature stuck, a terminal missing), run `rotor doctor` and
report what it says. Don't work around rotor by hand.
