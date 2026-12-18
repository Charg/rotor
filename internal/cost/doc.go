// Package cost reads Claude Code transcripts into a session's token and dollar totals, and keeps
// the per-job cost digests rotor writes at reap (state/costs/<NNNNN>.json).
//
// Transcripts are read only through this package (Find honours $CLAUDE_CONFIG_DIR). Find globs every
// project directory: a caller that knows the agent's working directory uses FindHinted (tries
// ProjectDir(cwd) first), and one resolving many sessions at once (reap's digest) uses an Index,
// which lists projects/ once; both find the file Find would. Prices are
// Prices; a model not in it counts tokens and no dollars. Refusal classifies an agent's API refusal
// by the one ordered list RefusalKinds, pinned by testdata/refusal-*.jsonl (internal/limit acts on
// it).
//
// Reap writes a job's digest (DigestPath, Digest) before removing anything: the job's serial, slug,
// kind and ticket count; each worker and grader session the event log's start events record (Refs:
// id, role (worker, grader, reviewer, judge), the ticket or unit a grader judged or the reviewer's
// name, round) with its transcript totals (Summarize), or missing when Claude Code's transcript is
// gone; and totals by role (totals.roles) and overall (totals.all), in tokens and dollars by token
// type. Missing sessions count in no total. It is rewritten only when its content changes (Write),
// a job whose log records no session gets none, and a failure goes into the reap's detail
// (dispatch.ReapResult.Digest) without stopping the reap. A new agent role's start note must match
// a Refs pattern, or its cost goes uncounted. `rotor stats` sums the digests (Load, Sum), with
// review (reviewers and judge) as its own column.
//
// A goal's spend is live (spend.go): GoalSpend sums the sessions the event log records for the
// goal's jobs (Refs) and its director's ticks and the board's forks of them (GoalRefs: the start
// notes "director tick <n> <addr>, session <id>" and "director fork of tick <n> ...", on events
// keyed goal:<slug>, which Refs never reads), running sessions included. A session a job's digest
// summarised comes from the digest (a reaped job's transcript may be gone); any other from its
// transcript. It reads through a SpendCache, kept between calls by a long-lived caller (the
// reconciler): session → path (Find once, again only when the path is gone) and path → (size,
// mtime, Session), so a pass summarises only transcripts that grew; a session with no transcript
// is looked for again only after MissRetry, and the reconciler's cache (Fresh = SpendFresh)
// summarises a growing transcript at most every 30s. A goal's jobs are job.GoalSerials. A tick's
// start note must match GoalRefs's pattern, or its cost goes uncounted.
package cost
