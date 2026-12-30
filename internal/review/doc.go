// Package review is the code review stage: a reviewed kind's satisfied job (job.Playbook.Reviewed)
// waits in ticket.Review while specialist reviewers judge the whole change, each in a worktree of
// its own, and a judge dedupes and verifies their findings into the round's report. An approved
// report moves the job on to merging; changes requested send it back to its worker.
//
// The reviewers' focus comes from rotor.toml (config.Reviewers): rotor's five defaults, embedded
// under prompts/, or a project's own prompt file or checks. rotor wraps every focus in its own
// frame (prompts/frame.md) and writes the judge's prompt (prompts/judge.md); projects change
// neither.
//
// The step is Stage (the reconciler's Reviewer, action Review). A review round is the job's n-th
// entry into review (RoundOf); every enabled reviewer that applies starts at once, the judge
// only once each has reported, failed or been skipped, and each agent's progress is its record,
// state/reviewers/<NNNNN>-<name>.json (RecordPath, -judge for the judge). Reviewers carry hc.RoleReviewer, the judge hc.RoleJudge, both
// with hc.LabelJob and hc.LabelReviewer (the reviewer's name, or judge); their tabs are
// r-<NNNNN>-<name> and j-<NNNNN>. Each works in its own review worktree (dispatch.ReviewWorktree)
// and gets ROTOR_SLOT through dispatch.SlotEnv.
//
// A reviewer with when globs applies to a round only when the job's diff against its base at the
// round's commit (base...sha, origin's copy of the base first) changes a file one of them matches
// (config.Reviewer.Applies); one without always does, and every one does when git can't give the
// diff. One that doesn't is skipped: its record is written once with State Skipped and no agent,
// worktree or slot, the step's note names it, the judge's prompt leaves it out and the report lists
// it as skipped. That is decided once per round. When every reviewer is skipped no judge runs: rotor
// writes the approved report itself and logs "review: no reviewer applies".
//
// An agent writes to $ROTOR_FINDINGS (state/findings/, live, removed when the job leaves review);
// rotor keeps each reviewer's findings and the judge's report per round in state/reviews/
// (RoundPath) and the last report in state/reports/<NNNNN>.json (ReportPath, LoadReport), never
// removed, reap included. A reviewer's findings file and the judge's report are parsed only through
// ParseFindings and ParseReport (an unusable one's reason is Problem). Unusable output gets one
// more agent, then the reviewer counts as failed (the judge still runs) or, for the judge, the job
// fails. An idle agent with no output goes through limit.Interrupted first: a refused one is left
// as it is, a bricked one relaunched for the same round (Stage.replace, through limit.Replaced).
// Send-backs (review → in-progress) count against max_review_rounds (SentBack, reset when the job
// is redispatched from ready), never max_attempts.
//
// A job back in review keeps its last approval, with no reviewer or judge, when that report was
// approved at a commit X that is an ancestor of the branch's head and every commit since on its
// first-parent line is a merge of commits already in the base with no hand-resolved file
// (grade.WorkerChanges; no own commit, even an empty one). Rotor writes the round's report with
// kept naming X and logs "approval kept from <X>" (Stage's keep). A changes_requested report never
// carries over. Nor does an approval given under another review config: Report.Config is a
// grade.Fingerprint of the judge's command and of each reviewer the round covered (name, blocking,
// focus text, command; currentConfig), never a skipped one, each part
// taken when its agent was launched (Record.Config). A different one is a full review, and the step's note says "approval not kept: review config
// changed"; so is a head whose diff brings in a reviewer the approval skipped, or drops one it
// covered. A report from before fingerprints has none and counts as unchanged, so upgrading rotor
// reviews nothing again; the kept report then carries the current one.
//
// When a review worktree can't get a slot (slot.ErrNone), Stage starts nothing for that agent and
// keeps the wait on its record (Record.Waiting, no State, its round's retries, problem and the
// bricked agent it replaces kept, Record.next, Record.Replaces, so the deferred start still goes
// through limit.Replaced in (*Stage).begin; written and logged only when new): not a failure, no
// retry.
//
// Only a person waives review (action.WaiveJob): Waive records the reason on the last report
// (Report.Waived) and (*Stage).Stop stops what review left. The `rotor: failed` escalation of a job
// failed at review names the stage and the report (Escalation.Stage, Report: `rotor: failed <NNNNN>
// at review - see <data>/state/reports/<NNNNN>.json and ...`), and the mgmt skill has a section for
// that line.
//
// A project changes only a reviewer's focus ([[reviewer]] prompt or checks, Focus; the defaults are
// DefaultFocus, prompts/<name>.md), never the frame or the judge's prompt. Prompt goldens live in
// testdata (TestPromptGoldens); regenerate them with `go test ./internal/review -update`.
package review
