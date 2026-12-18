// Package home resolves rotor's directories in the user's home, following the XDG base directory
// spec on Linux and macOS alike: the user config directory and each project's data directory, which
// holds its jobs (Jobs), its goals (Goals) and its runtime state (State) outside the repository. It imports no rotor
// package.
//
// A project's data directory (Project) is $XDG_DATA_HOME/rotor/projects/<project>/, else
// ~/.local/share/rotor/projects/<project>/, <project> being $ROTOR_PROJECT or the config's project
// key. It holds jobs/ (Jobs), goals/ (Goals) and state/ (State). config.Config.Data is this directory and
// config.Config.Root is the main checkout, for git, worktrees and the repo's own files: state and
// tracker paths are built from Data, never Root. A function that needs only state takes the data
// directory (data); one that needs both takes both. The old in-repository directory names are
// LegacyJobs and LegacyState, never string literals.
//
// Commands open a project through app.open (cmd/rotor), which refuses a main checkout still holding
// a job directory (<slug>-<NNNNN>/ with a file) in .scratch/ or any file in .rotor/
// (CheckMigrated). Migrate (`rotor migrate`) moves them. Other files in .scratch/ aren't rotor's:
// they never make a checkout unmigrated and Migrate leaves them. Migrate claims the data directory
// for the checkout (Claim, its checkout file), failing for a second checkout of the same project; a
// checkout whose recorded path is gone (moved, renamed) is taken over. A project with a
// project.toml never claims its data directory (checkHome in cmd/rotor).
//
// Every terminal rotor starts gets $ROTOR_PROJECT when rotor has it (PassEnv, through
// dispatch.AgentEnv for agents): the core starts terminals with its own environment. mgmt and the
// planner (and a goal director's tick) also get $ROTOR_JOBS (JobsEnv), and `rotor init` lists the data directory in
// .claude/settings.local.json's permissions.additionalDirectories so they can work on the jobs;
// skills name $ROTOR_JOBS, never a path.
package home
