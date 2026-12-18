// Package limit is the account hold: state/limited, raised when one of the project's agents stops
// on an API refusal (cost.Refusal) that says the shared Claude account can't take more requests for
// now: a usage limit, server throttling or an expired login. While it holds, the reconciler starts
// no agent (no dispatch, redispatch, grader, reviewer or judge), as when paused. Like
// internal/pause it is a plain file the reconciler reads every pass, so `rotor limit` reads it and
// `rotor resume` clears it while a board runs.
//
// A limit hold lifts a fixed usage_limit_backoff after the refusal, a throttle hold after
// throttle_backoff, and an auth hold only when a person runs `rotor resume`. Raising, raising again
// and clearing are event-log entries (Raise, Clear's callers); mgmt hears of a limit hold once per
// rateLimitType (State.Escalated) and of every auth hold (ParseEscalation).
//
// Refusals are classified by the one ordered list cost.RefusalKinds, pinned by
// internal/cost/testdata/refusal-*.jsonl. An idle agent's turn is read only through Check: once per
// terminal and turn (state/limit-turns.json, TurnsFile), from the session in the agent's record,
// raising the hold (Raise) for limit, throttle and auth. An agent with no session in its record (no
// {session} in its command) can't be checked. The reconciler checks every idle agent terminal at
// the start of a pass (watchTurns, before Plan); grading and review apply Interrupted, the one rule
// for an idle judging agent with no output, before counting it unusable, and leave a refused one as
// it is (no verdict, round file or retry; its terminal stays open). A goal director's tick with no
// result goes through Interrupted too (director.Ticker.Collect): a refused one is left for
// resumeAgents, and one whose session the hold bricked ticks again, no retry spent. While State.Holds(now), the
// plan holds every agent-starting action as WaitLimited beside WaitPaused, a pass skips one a hold
// raised mid-pass (heldSince), and grading and review start no agent themselves (Held). BackoffFor
// gives a hold's backoff. `rotor resume` (action.Resume) lowers pause and hold (Clear) and resets
// State.Escalated. `rotor limit` prints the hold; the board shows a LIMITED band.
//
// A raise whose detail ends in "; mgmt told" (a limit of a rateLimitType not in Escalated, or a new
// auth hold; ParseEscalation) becomes a `rotor: limited` escalation, dropped while pending once the
// hold ends (Ended). Throttling never escalates.
//
// Once the hold no longer holds (past Lifts, or cleared), the reconciler's resumeAgents (start of a
// pass, before watchTurns) sends each live, idle interrupted agent ResumeNote through
// hc.SendWhenReady, marking it Agent.Sending first (MarkSending; a marked one is never sent again),
// forgets gone ones (Gone), moves the told ones to State.Resumed (Resumed, with the turn the note
// went in at) and then lowers the hold (Lower, LoweredPrefix). Check watches a resumed agent's next
// idle turn: a hold refusal raises the hold again, a poisoned one marks it WatchBricked, anything
// else ends the watch.
//
// A bricked worker is replaced by the plan's Replace action (its Replaces the old terminal;
// (*dispatch.Dispatcher).ReplaceJob). A bricked grader, reviewer or judge is relaunched by its step
// for the same round with the same retries when Interrupted says bricked (grade's Grader.replace,
// review's Stage.replace; a replacement's note keeps a start note's form so cost.Refs counts its
// session). Every replacement goes through Replaced, and a replacement that is poisoned too is
// WatchGaveUp: left as it is, logged with BrickedAgainDetail on the job, which internal/escalate
// turns into `rotor: limited poisoned <NNNNN>`.
package limit
