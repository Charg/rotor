// Package role keeps the record of the Claude Code session each role (mgmt, the planner) runs:
// <data>/state/roles/<role>.json, and of each draft job's shaping session (the shaper role, rotor
// job shape): <data>/state/shapers/<NNNNN>.json. Claude Code's SessionStart hook writes it through
// `rotor role session` whenever the session's id changes (startup, resume, /clear, compaction), so
// it names the conversation the role's tab shows now. rotor init reads it to resume that
// conversation when it restarts the role. It imports only internal/home.
//
// Only the SessionStart hook writes a role's record (Path, Load, Save, which writes only on
// change), through the hidden `rotor role session`, which init installs in the main checkout's
// .claude/settings.local.json (setup.SettingsPath) and which records only when $ROTOR_ROLE (Env) is
// mgmt or planner, and a shaper's per job (ShaperPath, LoadShaper, SaveShaper). init sets
// ROTOR_ROLE on the mgmt and planner terminals it starts, never on the board, workers or graders.
// Code that needs a role's session reads the record.
//
// `rotor role session` always exits 0 (errors go to stderr) and prints to stdout, which goes into
// the agent's context, only for a role: one line of Claude Code's SessionStart hook JSON
// (HookOutput) whose additionalContext (Context(role, job, repo, checkout)) names the role and its
// skill, and for a shaper the job and, when set, the job's repo and checkout, even when recording
// fails. Change what a role session is told there; keep it a pointer to the skill, not a copy of
// it. A shaper whose job is a done spike is a triage session and is told TriageContext instead
// (TriageHookOutput, with ShapingProposalEnv's proposal when set): cmd/rotor decides that from the
// job's status, so both stay pure.
//
// A goal director's tick runs with Env set to Director and GoalEnv and TickEnv naming its goal
// and tick; it has no session record here. The CLI maps it to the ticket.Director actor
// (cmd/rotor's caller).
package role
