// Package director is a goal director's machinery outside the reconciler's plan. So far it is the
// measure runner: a goal's optional measure (goal.Measure), run in a terminal of its own after a
// goal job merges (a later job wires that) or on rotor goal measure.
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
