// Package board is what rotor's front ends know about a project: the files behind its board, loaded
// into plain data. What a front end shows about a job is decided here; internal/tui only draws it
// and handles input. So this package imports neither internal/tui nor a terminal library (Bubble
// Tea, lipgloss, glamour, ansi), directly or through another package: TestNoTerminalImports.
//
// # Files
//
// Files is everything read from the project's data directory, whole, on every load: jobs and their
// tickets, the event log, verdicts, the queues and holds, and the records other packages keep under
// state/, each read through the package that owns it. A front end never reads a job, a record or a
// goal itself (in a render least of all): a new one gets a field in Files and is loaded in load.
// Only a failure to list the tickets fails a load; anything else that didn't load is in Files.Err
// (ticket files that didn't parse in Files.Store.Problems) beside the rest.
//
//   - Reviews are the jobs' code reviews: the last report, and the reviewers' records while in
//     review (they are removed when the job leaves it), read through internal/review.
//   - Reports and Proposals are a done spike's: the report's first lines and its ## Conclusion, and
//     its kept proposals, open and closed.
//   - Goals (GoalInfo) are each goal's goal.md, measure history and director records under
//     state/director/, and its live spend. Spend means reading transcripts, so only LoadWithSpend
//     reads it, through the cost.SpendCache its caller keeps between loads (internal/tui's file
//     watcher). Load leaves it at zero and never reads a transcript: it is for a command that loads
//     once.
//
// internal/tui's WatchFiles decides when to load again: a new directory read here is watched there.
//
// # Decisions
//
// State is the files, the project's config, its terminals, the clock and, on a board that hosts the
// reconciler, its last pass. Its methods decide what a front end shows about a job: Section,
// Callout, Held, Line (the one state a card shows), PR, Worker and Actions. They are pure and
// return plain data: a new fact, rule or wording about a job goes here, with a case in its table test.
//
//   - An Action is a name, never a key; a Tone says how a text reads, never its colour. internal/tui
//     has the one table from each to its key and hint (actionKeys) and its style (toneStyles).
//   - A job is under Needs you exactly when Callout returns one, whatever its status: change what
//     needs a person there, never in Section or a front end's list. The rest go by status.
//   - Anything a job waits on a person for (a question, a failure, a PR to review or merge, a worker
//     to reap, proposals to triage) is a case of Callout, whose actions are a subset of Actions in
//     its order.
//   - Line has one state, the first that applies, in the order of the Line kinds.
//   - In review, Line is "reviewing <finished>/<total>" (a failed or skipped reviewer counts as
//     finished; the total is the repo's reviewers), then "judging", with a wait for a worktree slot
//     beside it; back in progress after a send-back it is "changes requested (round <n>/<max>)"
//     (review.SentBack of max_review_rounds). A job failed at review (job.FailedFrom) is its own
//     callout; a reviewer that failed in a round is never one.
//   - Per-job limits and reviewers come from the job's repo (RepoConfig).
//   - A hold is the reconciler's decision, from its pass or its record under state/, never written to
//     the job; it is stale after StaleDecision without a pass.
//
// # The JSON document
//
// rotor board --json (cmd/rotor/board.go) prints these decisions as one document, a contract with
// front ends outside this repository. Its fields are described in the command's help; the names of
// Section, Action, Tone and LineKind values are part of it. Its schema number goes up only when a
// field or a value is removed, renamed or changes meaning; adding one doesn't change it, and
// readers ignore what they don't know. A new decision here that a front end draws goes in the
// document too. The command writes nothing and takes no lock: Load and State must stay read-only.
package board
