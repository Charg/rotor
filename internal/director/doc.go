// Package director is a goal director's machinery: the pure planning of a goal's ticks, measures
// and holds (PlanGoal), the tick records, and the measure runner.
//
// PlanGoal(Facts) Decision is the only place a tick, a measure, a stop-trigger hold or the budget
// warning is decided; reconcile.Decide calls it per goal (step 3c, before dispatch) and its
// executor carries the actions out. Its order: a tick whose agent ended (TickEnded) is collected
// (Collect), whatever the goal's status. Then, for an active goal only, the stop triggers, every
// pass and never delayed, even while a tick runs: budget.total reached (goal.HoldBudget); the last
// usable measure point below the one before, taken after the goal last went active (Resumed;
// HoldRegressed); stop.failures goal jobs failed in a row (HoldFailures, default
// DefaultFailures); with a measure, no new best in stop.stall_jobs merged jobs (DefaultStallJobs)
// or stop.stall_dollars (default budget.total/4) of sessions started since (HoldStalled); max_jobs
// created with none ready and a trigger pending (HoldJobCap). The budget warning at budget.warn
// (DefaultWarn) is planned until the log has one at this budget.total (WarnDetail, FromLog). A
// threshold of 0 is its default, a negative one off. Counters count only what happened after the
// goal last went active, so a resumed goal isn't held again for what held it. Next, with a measure,
// a Measure when the measure repo's default head has no point yet (and the goal has ticked). Last
// the tick: a running one coalesces new triggers; a failed one gets one retry with its triggers
// (Retry), and a failed retry holds the goal (HoldTickFailed); a refused one ticks again with its
// triggers, no retry spent, once the account hold lets it. Otherwise the triggers are the pending
// ones from the log (FromLog: a goal job done, failed, sent back from review, or raising a concern,
// since LastTick.Since), "started" with no tick yet, a low ready queue (queue_depth, default the
// goal's worker share) and a measure that moved since the last tick. A queue that is only low
// never wakes a tick after one ran. A tick waits (Wait.Until) until [director] quiet has passed
// since the latest trigger and gap since the last tick ended; a pause or the account hold keeps it
// back (Wait.Paused). Only Tick starts an agent.
//
// A goal's last tick is its record, TickPath (state/director/<slug>/tick.json, TickRecord),
// joined with its terminal (TickRecord.Last): collected, it is its State; else running while its
// agent is busy, idle since before its prompt, or starting (no terminal, for StartingFor); else
// ended. Pending triggers come from the log, never stored, so a restart neither loses nor repeats
// one. A tick's start note is StartNote on the goal's event key; TickStarts reads the numbers back.
//
// Ticker.Start starts a tick: under the ticket lock it refuses (ErrTicking) while a director
// terminal of the goal is live or the last record is uncollected or starting, closes the goal's
// finished director terminals, and writes the record before anything starts (n one more than the
// log's start notes and the last record; the steering notes above NotesSeen, SteeringNotes, to
// acknowledge). The agent is config's DirectorCommand with goal.md's model, in the primary repo's
// main checkout, tab TickTab (d-<slug>), labelled hc.RoleDirector, hc.LabelGoal and hc.LabelTick
// (never hc.LabelJob), with ROTOR_ROLE=director, ROTOR_GOAL, ROTOR_TICK, ROTOR_RESULT
// (ResultPath), ROTOR_PROJECT and ROTOR_JOBS. Its first prompt is prompts/tick.md
// (RenderTickPrompt; goldens in testdata, go test ./internal/director -update). A failed start
// puts the old record back. A goal reaches a checkpoint through its result's "checkpoint" field:
// no command holds a goal at one.
//
// Ticker.Collect reads an ended tick (Collect action). With no result from an agent whose turn
// ended, limit.Interrupted rules first: a turn the account hold refused is left as it is, the record
// taking that turn so the tick reads as running until limit's resumeAgents tells it to carry on; a
// session the hold bricked (or that exited while it held) is TickRefused, ticked again with the
// same triggers, no retry spent. Otherwise ParseResult judges the result against LoggedOf (the
// events stamped with the goal and tick, read back as commands): usable is TickDone (its notes
// counted seen in NotesSeen; a checkpoint it names holds the goal, goal.HoldCheckpoint), unusable
// TickFailed with its problem. It writes the tick's log (TickLogPath, ticks/<NNNN>.json: triggers,
// session, times, cost, summary, phase, actions with reasons, unreported commands, notes
// acknowledged, measure before and after, problem) and the record's state, each only on change,
// then closes the terminal. Hook is the reconciler's director hook: Ticker for ticks, Measurer for
// measures.
//
// Measurer.Start (rotor goal measure <slug>) starts the run in tab MeasureTab (m-<slug>): a plain
// terminal running rotor goal measure --run <slug> in the measure repo's main checkout (goal.md's
// repo, "" the primary), labelled hc.RoleMeasurer (a Judges() role) and hc.LabelGoal, never
// hc.LabelJob. Under the ticket lock it refuses while a measurer of the goal is live, or while a
// started record names no terminal yet (StartingFor); otherwise it closes the goal's finished
// measurer terminals with their tabs, writes the record state/director/<slug>/measure.json
// (RecordPath: the head, (*dispatch.Dispatcher).DefaultHead of the measure repo, and the start
// time) and then the terminal and tab once started. A failed start removes the record.
//
// Measurer.Run (--run, inside the terminal) removes any measure worktree a killed run left
// (RemoveDetached, teardown first: never measure a leftover tree), adds the measure worktree (dispatch.MeasureWorktree,
// AddDetached owned by the goal, detached at the record's head; the repo's setup and teardown run
// unless measure.hooks is false), runs measure.command there through hook.OutputTo with
// measure.timeout (DefaultTimeout when unset), removes the worktree (teardown first, on
// app.Rollback's context) and appends a goal.Point (head, time, passing/total) to measure.jsonl
// (goal.AppendMeasure); the record gets its finish time and point. The output's last non-empty line
// is the result (ParseMeasure): {"passing":N,"total":M} with 0 <= N <= M and M > 0, or a bare
// finite number. A worktree or setup failure, a crash, a timeout or output ParseMeasure rejects is
// a point with Err (at most MaxErr characters, so measure.jsonl lines stay short): no data, never
// progress and never a regression.
package director
