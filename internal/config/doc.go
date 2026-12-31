// Package config loads a project's rotor.toml.
//
// A project is a Project (LoadProject): its repos ([[repo]] in
// $XDG_CONFIG_HOME/rotor/projects/<project>/project.toml, ProjectPath; the first is the primary)
// and the whole-project settings (ProjectKeys: project, max_workers, adhoc_weight, stall_after,
// usage_limit_backoff, throttle_backoff, [mgmt], [planner], [tracker], [slots], [director]), which come from
// project.toml when there is one and are copied into every repo's Config. Every other key is per
// repo, from that repo's own rotor.toml. Without a project.toml a project is the one checkout it is
// run in. A Config knows its project (ProjectOf); ForRepo(name) is the config of a job's repo (""
// the primary), and code that works one job uses it. Project.Ignored lists what project.toml leaves
// out, which doctor warns about. Compare checkout paths with SamePath (symlink-safe).
//
// Code review settings ([review], [review.judge], [[reviewer]], top-level max_review_rounds) are
// read only through the resolved view in review.go: Config.Reviewers (the enabled reviewers in
// order: rotor's five defaults, each replaced by a project reviewer of its name, then the project's
// own, every command resolved), Config.ReviewCommand and Config.JudgeCommand. Never read
// ReviewerConfigs or a raw Command field elsewhere: the fallbacks (reviewer, then [review], then
// [grader]) live there. JudgeName and LandingName are reserved reviewer names.
//
// A worker or grader command may carry {session} (SessionPlaceholder), which every launch replaces
// with a fresh id (dispatch.ExpandSession). Only mgmt and the planner take Agent.Resume; it
// defaults to DefaultResume only while the role's command is the default claude, and the planner
// inherits mgmt's resume with its command.
//
// The whole-project Tracker (key pattern, url with {key}) says what a tracker key looks like; Slots
// (min..max, optional busy probe) is the worktree slot range, zero being off. local_accept = "auto"
// (AcceptAuto) is valid only with merge_policy = "local" and local_push: ask Config.AutoAccept,
// never the keys. SharedTouches and DiffHolds are per repo (internal/reconcile). Director paces a
// goal director's ticks (quiet, gap; internal/director) and names their agent: read it only through
// DirectorCommand, which falls back to the planner's command, then mgmt's.
//
// [ship] (Ship, ship.go) is per repo: build and deliver commands, when globs, timeout (default
// DefaultShipTimeout) and keep (DefaultShipKeep); without build ship is off (Ship.Enabled), and
// deliver without build is an error. ShipWorktree and ShipArtifacts are where internal/ship builds
// and keeps a repo's builds.
//
// [preview] (Preview, preview.go) is per repo too: build, deliver and teardown commands, when
// globs and timeout (default DefaultPreviewTimeout); without build previews are off
// (Preview.Enabled), and deliver or teardown without build is an error. PreviewArtifacts is where
// internal/ship keeps each job's preview build.
//
// Personal choices (the board's theme) go in the user config file, User (user.go,
// $XDG_CONFIG_HOME/rotor/config.toml), never in the project's checked-in rotor.toml.
package config
