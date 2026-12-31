// Package goal parses, edits and stores goals: the long-running objectives a goal director works
// toward by creating jobs until the goal is met. A goal lives in <data>/goals/<slug>/ (home.Goals,
// beside home.Jobs), never as a job: it has no worktree, branch, worker or PR.
//
// Layout of a goal's directory and its state:
//
//	goals/<slug>/goal.md       the definition and state (Frontmatter) and the objective (body)
//	goals/<slug>/notes.md      the director's learned rules and current phase; a person may edit it
//	goals/<slug>/steering.md   steering notes (rotor goal note, AppendNote), each with an id n<k> and a time
//	state/director/<slug>/     the director's records (StateDir): measure.jsonl (MeasureFile), ticks
//
// goal.md's state fields (status, hold) change only through Transition, which runs under
// ticket.Lock, re-reads the goal, checks the move against Rules (Check) and its guards, writes the
// file atomically and appends one event to the event log keyed EventKey(slug) ("goal:<slug>"). Job
// serial parsers (job.ParseSerial, cost.Refs) skip that key, so existing readers of the log ignore
// goal events. Other edits (budget.total, through rotor goal budget) go through Update, which logs
// an event with from and to both the goal's status. Never edit goal.md's frontmatter ad hoc.
//
// Statuses: draft (written by the planner, no ticks), active (the director ticks), held (Hold says
// why: a stop trigger, a failed tick, a checkpoint or a person's pause), confirm (the director
// proposed done; a person accepts or reopens), done and abandoned (both final). Who may make each
// move is Rules; Transition's guards beyond the actor:
//
//   - → held needs a Hold reason: a person (or mgmt) holds only with HoldPaused, the director only
//     with HoldCheckpoint, rotor with any. Leaving held clears hold.
//   - draft → active needs done_when.
//   - active → confirm needs done = confirm; active → done needs done = director. With a measure
//     set, those moves and confirm → done need the last usable measure point (LastMeasure) to meet
//     done_when (Met); without one, the director's or the person's judgement stands.
//
// Goals active, held or confirm (Status.Shared) share max_workers with ad-hoc jobs by weight:
// Weights (ShareWeight, default 1; config's adhoc_weight for AdHoc) and Shares (largest
// remainder). internal/reconcile dispatches by them and doctor reports them. Holding says whether a
// job's goal is held: its jobs then start no worker and send-backs park their feedback
// (dispatch.TellJob).
//
// Jobs name their goal in their spec's goal field (internal/job). rotor goal commands go through
// internal/action, so the board and the CLI call the same functions.
package goal
