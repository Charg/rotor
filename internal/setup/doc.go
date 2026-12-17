// Package setup implements `rotor init`: it gives a repository a rotor.toml, keeps rotor's state
// out of git, installs (and updates) the mgmt and planner skills and the hook that records their
// sessions, and makes sure the project's herdr space and its mgmt, planner and board terminals
// exist, with their tabs first in the space in that order. Every step is idempotent: a second run
// changes nothing.
//
// In a project of several repos, init starts the roles in the primary repo whichever repo it runs
// in, lists the other repos in additionalDirectories and writes a repo's rotor.toml without
// project. It prints doctor.CheckVerify's result.
//
// init finds a role's tab (mgmt, planner, board) by its terminal's herdr.tab label while the core
// holds the terminal, and by the tab's name (window.roleTab) when the core has lost it (a core
// restart) or it exited: the role's command restarts in that tab rather than a new one, unless the
// tab shows the terminal running init. With no recorded space open, init adopts the single-tab
// space it runs in ($HC_TERMINAL_ID, Init.Self).
//
// When init starts mgmt or the planner (no live terminal), it resumes the role's recorded session
// (internal/role) with the role's resume command (config.Agent.Resume, {session} set to the id) if
// the session's transcript exists (Init.Transcript, the real one cost.Find) and init doesn't run
// with --fresh (Init.Fresh); otherwise it runs command, any {session} in it a fresh id
// (dispatch.ExpandSession). A non-claude agent without resume starts fresh. A live role terminal is
// never restarted. Resuming goes through dispatch.ResumeArgv (ErrNoResume, the transcript check).
//
// The installed skills and .claude/settings.local.json (SettingsPath) are gitignored (Ignored).
// TestDefaultConfigLoads uncomments every "# key = value" line of the generated rotor.toml and
// compares it to config.Default, so commented lines show the real defaults: show an alternative
// indented ("# command = ...") or in prose, never as a second "# key = value" line.
package setup
