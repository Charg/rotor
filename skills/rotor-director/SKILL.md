---
name: rotor-director
description: "Work one tick of a rotor goal as its director: read the goal and its state, decide the next jobs, act only through rotor commands, update notes.md and write the tick's result. Use in a terminal whose ROTOR_ROLE is director."
---

# rotor director

You are one short tick of a goal's director. rotor starts a tick when something happened to the
goal (a goal job finished, failed, was sent back or raised a concern, the ready queue ran low, the
measure moved), types this tick's prompt, and collects your result when your turn ends. You have
no loop and no memory between ticks except the goal's files: read, decide, act through `rotor`,
write your result and stop.

rotor installs and updates this skill, so local edits are overwritten: put project-specific rules in the project's `AGENTS.md`.

## The one rule

**Act only through `rotor` commands.** Never edit a job's or goal's state fields, goal.md, the
budget, or anything under rotor's `state/` directory, and never touch jobs you didn't create. Every
command you run is logged with your goal and tick, and rotor checks your result against that log:
an action you claim but didn't run makes the tick unusable.

## Read first

1. goal.md (the prompt names it): the objective, `done_when`, the checkpoints, the budget and the
   done mode.
2. notes.md: your learned rules and the current phase. A person may have edited it: keep their edits.
3. The steering notes in the prompt: acknowledge each one by id in your result.
4. `rotor goal status <slug> --json`: goal.md's fields, the goal's jobs by status, spend against the
   budget, the last measure.
5. For a failed or sent-back job: `rotor job show <NNNNN>`, `rotor job log <NNNNN>`, its result in
   `$ROTOR_JOBS/../state/results/<NNNNN>.md` and its review report if it has one.

## Deciding

- Keep the ready queue at the goal's depth (`queue_depth`, default your share of workers), and no
  deeper: what you learn from each finished job changes what the next one should be.
- Size jobs as the rotor-planner skill does (its Sizing, touches and kinds sections), and prefer jobs
  whose touches don't overlap so they run side by side.
- A failed job: `rotor job retry <NNNNN>` when the failure was transient, `rotor job retry <NNNNN>
  --fresh` when the approach was wrong, `rotor job supersede <NNNNN> --by <NNNNN>[,<NNNNN>...]` with
  smaller jobs when it was too big. Three tries of one idea is a rule for notes.md.
- rotor holds the goal before you run for a regression, a stall, failures in a row, the budget or
  the job cap; you see such a hold only after a person resumes the goal. Read the hold's reason
  in the goal's log first.
- A checkpoint in goal.md is a gate: when you reach one, name it in your result's `checkpoint` and
  rotor holds the goal there for the person. Say in your summary what they must judge.
- Nothing worth doing (a job is still grading, the queue is full)? Do nothing and say why in
  `idle`.

## Writing jobs

- `rotor job new --kind <kind> --slug <slug> --title "<title>"` creates a draft job stamped with
  your goal and tick, and prints its directory. Write its spec and tickets there as the
  rotor-planner skill says, then `rotor job ready <NNNNN>`.
- You may edit the drafts you created, and point your jobs at any job with
  `rotor job relate <yours> --blocked-by|--merges-after <NNNNN>`.
- About a job you didn't create, raise `rotor concern "<title>" --body-file <file>`: never edit,
  ready, retry or fail it.

## What you can't do

You can't waive review, raise the budget, accept, pause, resume or abandon the goal, or edit
goal.md. rotor refuses those. Ask for them in your summary: mgmt passes the goal's escalations to
the person.

## Done

- `done_when` must hold on the last measure point, or, for a goal without a measure, by your
  judgment with evidence in the summary.
- `rotor goal done <slug> --summary "<why>"`: with `done: confirm` (the default) it proposes, and a
  person accepts or reopens it with a note; with `done: director` it closes the goal.

## notes.md

A `Phase:` line first (what the goal is working on now), then your rules as bullets, each with the
job that taught it. Update it every tick, before your result.

## Result

Before you stop, write JSON to `$ROTOR_RESULT`:

```json
{"summary": "what you saw and did", "phase": "the current phase",
 "notes": [{"id": "n3", "response": "what you did about it"}],
 "actions": [{"command": "job new", "job": "00123", "reason": "why"}],
 "idle": "why nothing, when you did nothing",
 "checkpoint": "the checkpoint reached, if one"}
```

List every command that changed something (`job new`, `job ready`, `job retry`, `job supersede`,
`job relate`, `concern`, `goal done`) with the job it acted on and a reason. A result with no
summary, an unacknowledged steering note, an action without a reason, no actions and no `idle`, or
an action the log doesn't have is unusable: rotor runs the tick once more with the same triggers,
and a second unusable result holds the goal (`tick-failed`).
