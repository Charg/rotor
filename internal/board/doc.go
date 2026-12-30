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
package board
