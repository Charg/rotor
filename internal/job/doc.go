// Package job parses, edits and stores rotor jobs: the jobs/<slug>-<NNNNN>/ directories whose
// spec.md carries the job's state in YAML frontmatter. Jobs use the ticket statuses and a state
// machine per kind (Playbook, Check).
//
// A job is the unit of work: one worktree, branch, worker and PR, with the full lifecycle of its
// playbook's rules (RulesFor): in-progress, grading, review (ticket.Review, the code review stage,
// when its playbook is Reviewed and [review] is enabled; Playbook.Satisfied), merging
// (ticket.Merging, the PR or local-accept stage) and done. Its tickets are a checklist with status
// draft, ready or done (ticket.Rules); the worker makes one commit per ticket with a `Rotor-Ticket:
// <NNNNN>/<NN>` trailer. Event-log entries written before job 00055 named the PR stage review, so
// match statuses on the raw string. A ticket file in review is a legacy ticket
// (ticket.LegacyStatuses). A failed job whose recorded PR was merged outside rotor moves failed →
// done, by rotor only ((*merge.Watcher).WatchFailed). A ready or failed job never dispatched (Dispatched)
// can be parked back to draft (action.ParkJob checks that; the rules alone don't). State changes only
// through Transition, never by editing frontmatter.
//
// A job's kind chooses its playbook (PlaybookFor, (*Job).Playbook, Check), and code outside this
// package never compares f.Kind; IsInbox finds the concern inbox.
//
//   - feature: tickets, each graded by an agent, then code review.
//   - bug: reproduced with a failing test first; it may have no tickets (its commits then carry the
//     bare serial, `Rotor-Ticket: <NNNNN>`) and is graded as a whole.
//   - chore: may also have no tickets and is graded by `rotor grade verify` alone, with no grader
//     agent.
//   - spike: a question to answer, not a change to make. Its spec needs a "## Questions" section
//     and it has no tickets; its worker writes a report (the result file, with a "## Conclusion":
//     Conclusion) and returns its recommended follow-ups as proposals (internal/proposal), and its
//     commits are prototypes that never merge. By-catch is still a concern. A grader judges the report as a
//     whole, and a satisfied spike goes straight to done with no merging stage and no PR: rotor
//     keeps the result as report.md in its directory (KeepReport) and the files its branch changed,
//     at the branch tip, under prototypes/<repo path> beside it (PrototypesPath, KeepPrototypes),
//     and the reaper deletes its worktree and branch. Concerns cite a prototype by its kept path,
//     never the branch.
//   - inbox: the standing concern inbox, never dispatched.
//
// A job's touches ((*Job).Touches) are its tickets' touches; a ticketless bug or chore declares
// them in its spec's touches instead. Readying refuses a job with both, and a ticketless chore with
// neither (Playbook.NeedsTouches). Two jobs of one repo overlap by declared touches through Overlap
// (Claimed drops what the repo's shared_touches cover), shared by internal/reconcile and
// internal/merge.
//
// Adding a kind: register its playbook in kind.go, add a worker prompt section
// internal/dispatch/prompts/<kind>.md (it falls back to feature.md), and, if it is graded as a
// whole by an agent, an entry in grade.unitPrompts. Ask the grading mode WholeUnit() or Agent()
// rather than comparing it to GradeVerify or GradeWholeUnit.
//
// A job's tracker refs (spec refs and closes, (*Job).Refs and Closes, in that order as
// (*Job).TrackerRefs) are only references to external issues (Jira, Linear): rotor never calls a
// tracker's API, holds no tracker credentials and syncs nothing. A ref is a key or an http(s) URL
// (IsRefURL); the whole-project config.Tracker says what a key looks like. Readying checks them
// with CheckRefs(f, cfg.Tracker.Key) (through action.ReadyJob's tracker), and a ref becomes a URL
// only through RefURL(ref, cfg.Tracker.URL). Tracker keys go in the branch name
// (dispatch.JobPlanFor) and the PR body (merge.TrackerSection), never the PR title.
//
// A job drafted from a spike's proposal, or one a proposal was closed into, names it in its origin
// field ("<NNNNN>/P<n>", SetOrigin); only closing the proposal sets it.
//
// Jobs are created only by New (`rotor job new`): it picks the next serial under the ticket lock
// and writes a draft skeleton (Skeleton), so two creators never share a serial.
//
// A job may work toward a goal (internal/goal): its spec's goal field names the goal's slug and
// created_by who wrote it ("tick <n>" for a director's tick, stamped by New), both omitted for an
// ad-hoc job.
// Readying refuses a goal that doesn't exist (CheckGoal, through action.ReadyJob).
//
// Readying checks merges_after with CheckMergesAfter: no self, no missing job, no job also in
// blocked_by, no cycle through both. Dispatched says whether a job ever moved ready → in-progress.
//
// A failed job may be superseded (failed → superseded, final; action.SupersedeJob, `rotor job
// supersede`): its superseded_by names the jobs that replace it (CheckSupersede: they exist, and
// no cycle). Whoever waits on it, through blocked_by or merges_after, waits instead until every
// replacement resolves: Resolved is the one test of "done enough to wait on" (done, or superseded
// with every replacement resolved), used by the reconciler, dispatch, merge.WaitingOn and the
// board. A new blocked_by or merges_after must name the replacements, not the superseded job
// (CheckNotSuperseded, on readying and relate). The reconciler reaps a superseded job as it does a
// done one, backing up its branch.
// FailedFrom reads, from the event log's raw strings, the stage a failed job last failed at; failed
// → merging is a human-only rule Transition allows only when that stage was review (a waive,
// action.WaiveJob).
package job
