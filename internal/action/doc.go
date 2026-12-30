// Package action is what a person does to a job: ready it with its draft tickets, answer its
// worker, fail it, retry it, focus its worker, read its log and accept it locally; and ready a
// single draft ticket. The `rotor job` and `rotor ticket` commands and the board's keys both call
// it, so a key does exactly what its command does.
//
// State changes go through internal/job and internal/ticket transitions. AnswerJob also relays the
// answer to the worker; an answer that can't be relayed at once waits in ticket.AnswerPath until
// DeliverAnswers (run by the reconciler) or a redispatch hands it over.
//
// The escalation line for a finished job is `rotor: job-done`.
//
// Files open in the editor through EditorCommand ($EDITOR, else vi); the board runs it through
// tea.ExecProcess, a command runs it with the terminal attached.
//
// ReadyJob checks the job's tracker refs (its tracker argument, job.CheckRefs) and merges_after.
// Refs and OpenRefs list and open them (`rotor job refs [--open]`, board key t).
//
// ParkJob (`rotor job park <NNNNN>`, board key P) is the only way a ready or failed job goes
// back to draft, and only before its first dispatch (job.Dispatched); for a person, or a director on
// its own jobs. It moves the job to draft with its ready tickets in one job.Transition (From: the
// status it read), so a parked job is exactly a draft: readying it again is no retry and raises no
// escalation. A dispatched job is refused: a ready one is failed instead, a failed one retried.
//
// Any failed → ready move is a retry (`rotor job retry`, `rotor job ready`, board key R), which the
// reconciler resumes (reconcile.Retries, dispatch.ResumeJob). RetryFresh (`rotor job retry
// --fresh`) reaps the job first, backing its branch up, then readies it.
//
// A goal director's tick (IsDirector: $ROTOR_ROLE=director, caller ticket.Director) acts only on
// the jobs it created: every command that readies, retries, parks, supersedes, edits (a ticket
// readied, rotor job relate) or tells a job (TellJob, from TellFromDirector) calls DirectorMay first, which allows it only on a job whose
// goal is $ROTOR_GOAL and whose created_by is set (OwnJob), and refuses failing any job. On its
// goal's other jobs it may only point its own at them with RelateJob (`rotor job relate`, the
// readying checks on a draft or never-dispatched ready job) and raise concerns. The job and ticket
// rules list Director only on draft → ready, ready → draft, failed → draft, failed → ready and
// failed → superseded; a waive stays Human-only.
//
// Only a person waives review: WaiveJob (`rotor job waive <NNNNN> --reason "<why>"`, board key W)
// moves a job in review, or failed at review, to merging as the human actor, with the transition's
// detail `waived: <reason>` (WaivedDetail), records the reason on the last report (review.Waive,
// Report.Waived; merge.ReviewNotes then lists its blocking findings as waived in the PR body) and
// stops what review left ((*review.Stage).Stop, on app.Rollback; a failure is a note, not an
// error). The command refuses when $ROTOR_ROLE or $ROTOR_JOB is set (PersonOnly, a guard, not
// security): mgmt may suggest a waive, never run one. It takes no board lock, so it works beside a
// running board.
//
// TellJob (`rotor job tell <NNNNN> <message>`, board key T on an in-progress job) steers a running
// worker: dispatch.Tell of TellMessage or, with no live worker, waiting feedback after any already
// waiting. It logs `tell: <outcome>: <text>` and refuses a draft, ready or done job (Tellable). The
// command refuses a job's worker or judging agent (TellerOnly: $ROTOR_JOB, $ROTOR_GRADING), but not
// mgmt.
//
// ShapeJob (`rotor job shape <NNNNN>`, board key B) opens a draft job's shaping session: the
// planner's agent (Config.Planner, its command, or its resume for the recorded session when the
// transcript exists, dispatch.ResumeArgv) in the primary repo's main checkout (cfg.ForRepo(""),
// where init installs the SessionStart hook, the skills and the access entry; never the job's
// repo's, which has none of them), in tab s-<NNNNN> (ShapeTab), labelled hc.RoleShaper and
// hc.LabelJob. A live one is focused, never started twice; its finished terminals are closed before
// a new start. Its env is ROTOR_ROLE=shaper (role.Shaper), ROTOR_SHAPING=<NNNNN> (role.ShapingEnv),
// $ROTOR_JOBS and $ROTOR_PROJECT, plus, for a job of a repo other than the primary,
// ROTOR_SHAPING_REPO and ROTOR_SHAPING_CHECKOUT (role.ShapingRepoEnv, role.ShapingCheckoutEnv: the
// job's repo and its main checkout); never ROTOR_JOB (a worker's) nor ROTOR_ROLE=planner (it would
// take over the planner's record). A shaper is neither Terminal.Judges() nor the job's worker: code
// that finds a job's worker or leftovers among its terminals skips Terminal.Shapes(). rotor never
// closes a live shaper's tab: the human does. Whether a job can be shaped is Shapeable, for the
// command and the board alike. A done spike with open proposals (Triage, OpenProposals) gets the
// same session, tab, labels, record and env to triage them with the human; Shape.Proposal (`rotor job
// shape --proposal P<n>`, one of its open proposals) adds ROTOR_SHAPING_PROPOSAL (role.ShapingProposalEnv),
// and its session start (role.TriageContext) says it triages rather than shapes.
//
// A done spike's proposals (internal/proposal) are triaged through ListProposals, CloseProposal,
// ReopenProposal and DraftProposal (`rotor proposal`, and the board's X, which closes every open one
// with one note). Only a person or the planner runs the ones that change a proposal
// (ProposalTriager): never mgmt, a goal director, a job's worker or a judging agent. Closing a
// proposal into jobs sets each one's origin (job.SetOrigin), the only code that does; DraftProposal
// writes a draft job (job.New with the proposal's kind, slug, title, touches, repo and body, its
// after as blocked_by where the proposal it comes after went into exactly one job) and closes the
// proposal into it. Each change logs an event keyed by the proposal's ID.
//
// Goals (goal*.go) are worked the same way: each `rotor goal` command calls one function here
// (NewGoal, StartGoal, PauseGoal, ResumeGoal, SetGoalBudget, NoteGoal, GoalStatusOf, ShapeGoal,
// DoneGoal, AcceptGoal, ReopenGoal, AbandonGoal, MeasureGoal and RunGoalMeasure, the latter two
// through internal/director's Measurer), which moves the goal only through goal.Transition
// or goal.Update. The caller guards who may run it: PersonOnly for start, resume, budget, accept,
// reopen and abandon, PersonOrMgmt for pause, NotMgmt for new; done is the director's, which the
// rules enforce. AbandonGoal parks the goal's never-dispatched ready jobs (ParkJob) and fails those
// dispatched before (FailJob, AbandonDetail); its draft, running and merging jobs are left alone. GoalStatus
// is the read model (`rotor goal status --json`) the director and the board share; GoalSpend is the goal's
// live spend (cost.GoalSpend over its jobs, job.GoalSerials, and its ticks). ShapeGoal is ShapeJob for a draft goal: tab s-goal-<slug>, labelled
// hc.LabelGoal (never hc.LabelJob), env ROTOR_SHAPING_GOAL (role.ShapingGoalEnv), its session
// recorded under role.GoalShaper(slug).
package action
