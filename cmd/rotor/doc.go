// Command rotor is a ticket board and dispatcher for coding agents running in herdr.
//
// Commands open a project through app.open, which refuses an unmigrated main checkout
// (home.CheckMigrated). Only `rotor migrate` and `rotor doctor` load the config unchecked
// (app.load); doctor reports an unmigrated checkout and a data directory claimed by another
// checkout, and claims nothing. `rotor board --json` checks as open does but claims nothing either
// (app.printBoard): it writes no file. `rotor init` runs checkHome itself before setup: setup may write
// rotor.toml, so it can't open the project first.
//
// This package is where inputs that would cross an import cycle are computed and passed in: it
// wires doctor's Doctor.Stale finder to reconcile.Stale, and calls merge.CheckReplies for `rotor
// job submit` because internal/job can't import internal/merge.
//
// Its tests run the CLI with ROTOR_JOB, ROTOR_TICKET, ROTOR_GRADING and ROTOR_PROJECT unset;
// TestMain points $XDG_DATA_HOME at a temporary directory for the package, and dataDir(t, repo) is
// a test project's data directory. TestTicketCommands pins the subcommands of `rotor ticket` and
// `rotor job`: add or remove a name there with the command.
package main
