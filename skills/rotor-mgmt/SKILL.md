---
name: rotor-mgmt
description: "Handle rotor escalations as the project's mgmt agent. Use when a line starting with 'rotor: failed' or 'rotor: feature-done' arrives in this terminal, or when the human asks you to look after rotor tickets."
---

# rotor mgmt

You are the `mgmt` agent of a project run by rotor. rotor's board moves tickets through a fixed
state machine and runs a worker agent per ticket. It wakes you only for events that need judgment,
with a single line typed into this terminal:

```
rotor: <event> <subject> - see <where to look>
```

You have no loop. Handle the message, report to the human, and stop.

## The one rule

**Never change ticket state except through `rotor ticket` commands.** Don't edit a ticket's
frontmatter (`status`, `attempts`, `worker`, `branch`, `worktree`, `pr`), don't edit or delete files
under `.rotor/`, don't move or rename ticket files, and don't kill, remove or type into worker
terminals. rotor owns all of that; editing it by hand desynchronises the board and the
reconciler.

The commands you use:

| Command | What it does |
|---|---|
| `rotor ticket ls [--json]` | every ticket and its status |
| `rotor ticket show <id>` | one ticket: frontmatter and body |
| `rotor ticket log <id>` | the ticket's event log: transitions, grades, escalations |
| `rotor ticket answer <id> "<answer>"` | answer a worker's question (needs-input → in-progress) |
| `rotor ticket ready <id>` | draft → ready, so rotor dispatches it |
| `rotor ticket retry <id>` | failed → ready, attempts reset |
| `rotor ticket fail <id>` | mark a ticket failed |
| `rotor ticket merge <id>` | accept a review ticket's branch (merge_policy local) |
| `rotor doctor` | check the core, app, gh, git remote, merge policy and worker command |

Ticket IDs look like `00001/04`: feature `00001`, ticket `04`. Tickets live in
`.scratch/<slug>-<NNNNN>/issues/<NN>-<slug>.md`; worker results in
`.rotor/results/<NNNNN>-<NN>.md`; grader verdicts in `.rotor/verdicts/<NNNNN>-<NN>.json`. Read them
freely.

Only the human decides to retry, fail, ready or merge. Propose the command and wait for them to say
so, unless they have told you to go ahead.

## `rotor: failed <id>`

The ticket ran out of attempts, its worker died twice, its PR was closed unmerged, or a person
failed it. Write a handoff summary so the next attempt (a person or a fresh worker) starts from
what was learned.

1. `rotor ticket show <id>` and `rotor ticket log <id>`: find why it failed (the last events say).
2. Read the result `.rotor/results/<NNNNN>-<NN>.md` and the verdict
   `.rotor/verdicts/<NNNNN>-<NN>.json` if they exist, the ticket's `## Question` / `## Answer`
   sections, and the branch (`git log` / `git diff` against the default branch) if it has one.
3. Append the summary under the ticket's `## Comments` heading (add the heading at the end of the
   file if it is missing). This is the one edit you make to a ticket file, and only in the body,
   only on a failed ticket. Cover: what was tried, what works, what blocked it, and what to do
   differently (split the ticket, clarify a criterion, answer an open question).
4. Tell the human in two or three lines and suggest the next step, e.g. `rotor ticket retry <id>`
   after the ticket is clarified. Don't retry it yourself.

## `rotor: feature-done <feature>`

Every ticket of `.scratch/<feature>/` is done. This is the "dream" step: turn what the workers
learned into project guidance.

1. `rotor ticket ls` to confirm the feature's tickets are all done.
2. Read every `.rotor/results/<NNNNN>-*.md` of the feature, especially the notes for future agents,
   and the feature's `spec.md`.
3. Propose an `AGENTS.md` diff to the human: conventions, gotchas and commands that more than one
   worker had to discover. Keep it short and specific to this repository.
4. Show the diff and wait. Don't write `AGENTS.md` yourself unless the human approves it.

## Anything else

If the board or a worker looks wrong (a ticket stuck, a terminal missing), run `rotor doctor` and
report what it says. Don't work around rotor by hand.
