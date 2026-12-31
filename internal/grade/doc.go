// Package grade grades a submitted job: one grader per ticket, run at once in the job's worktree,
// and acts on their combined verdict (see gradeJob, Combine); or, for a kind that grades the whole
// unit (job.GradeWholeUnit), one grader for the whole job; or, for a kind graded by verify alone
// (job.GradeVerify), one plain terminal running `rotor grade verify`.
//
// Grading takes several reconciler passes, so Grade is one idempotent step. A step starts the
// graders the round lacks, each in a temporary tab and recorded in state/graders/<NNNNN>-<NN>.json;
// once a grader has finished its turn, exited or gone, a later step reads its
// state/verdicts/<NNNNN>-<NN>.json and removes its terminal and tab. A missing or invalid verdict
// gets one more grader, then counts as failed. Once every ticket has a verdict, the job moves:
// satisfied → merging, needs_revision → in-progress with the feedback sent to the worker (bounded
// by max_attempts), failed → failed. A resubmission regrades only the tickets it touched (Regrade),
// behind a run of the verify commands (Grader.gate).
//
// The round is the number of in-progress → grading moves of the job in the event log, so a record
// left by an earlier round (or a board killed mid-step) is recognised as stale and never acted on
// twice.
//
// Loops over what a job's graders judge go through Subjects(f), so a new grading mode changes only
// Subjects; a kind graded as a whole by an agent has its prompt in unitPrompts. Graders carry
// hc.LabelGrades (the ticket they judge, or the bare serial for a whole-unit grader or a verify
// gate, which is also its $ROTOR_GRADING) and hc.LabelJob. A whole-unit grader's (or verify gate's)
// record is state/graders/<NNNNN>-unit.json (GraderRecordPath); <NNNNN>.json is the feedback record
// (LoadRecord). Graders get ROTOR_SLOT through dispatch.SlotEnv.
//
// A resubmitted per-ticket job regrades only the tickets Regrade picks: a ticket whose last verdict
// was satisfied (Kept, state/graded/<NNNNN>-<NN>.json, saved with the HEAD it was graded at) keeps
// it when no commit since carries its trailer and no file the worker changed since (the branch's
// own commits, and only hand-resolved files of its merges; WorkerChanges) matches its touches or
// its own commits' files. The verdict must also have been given under the current config: Kept.Config
// is a Fingerprint, taken when the grader is launched, of the grader's command, the grader prompt
// template in use (the embedded one or the [grader] prompt file, not the rendered prompt) and the
// ticket's title and body. A different one regrades the ticket ("regrading <id>: config changed since
// round <n>" in the step's note); a Kept from before fingerprints has none and counts as unchanged, so
// upgrading rotor regrades nothing. When any ticket is kept, the round first runs the verify gate
// (Grader.gate: the verify-only grader under the job's own grader record); a failure sends the job
// back with no agent grader. A kept ticket has a done grader record for the round marked Kept, so
// it counts as graded; the job itself is the first of Subjects for a per-ticket job (its gate, done
// with no terminal when the round needs none), and a busy grader judging the job itself holds the
// whole grading step.
//
// Every grading round's verdict is kept in state/rounds/ (RoundVerdictPath:
// <NNNNN>-<NN>.r<round>.json for a ticket, <NNNNN>.r<round>.json for the job itself, a whole-unit
// grader or verify gate), written by recordVerdict when stepGrader collects it (an unusable round's
// file holds the synthesized failed verdict; a kept ticket gets none) and only when its content
// changes. The live state/verdicts/ file is removed at the next launch; the round files never are,
// reap included. Code that measures grader quality reads past verdicts there, never from agent
// transcripts.
//
// Every grader record (ticket, whole-unit, verify gate) saves the branch head at launch
// (Record.Head, (*Grader).branchHead). On every satisfied non-spike verdict saveGradedHead keeps
// the head the graders judged in state/graded/<NNNNN>.head (LoadGradedHead) only when all of the
// round's agree, else none; never the branch tip at collection. Auto-accept lands only that commit
// (or the review's approved one; internal/merge).
//
// An idle grader with no output goes through limit.Interrupted before it counts as unusable: a
// refused one is left as it is, and a bricked one is relaunched for the same round with the same
// retries (Grader.replace). No grader starts while the account hold holds (limit.Held).
//
// LandingVerifyArgs is the pre-push verify's `rotor grade verify --landing <NNNNN>` (no touches
// check). JobConflictFeedback and ReleasedNote word the messages merging sends back; the Verdict*
// constants are also a PR reply's triage (fixed, declined, asked).
//
// The feature and bug grader prompts are pinned by TestGraderPromptsCheckAgentInstructions.
package grade
