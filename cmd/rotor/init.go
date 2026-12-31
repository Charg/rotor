package main

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/setup"
)

// envTerminalID is the core address of the terminal a command runs in, set by herdr.
const envTerminalID = "HC_TERMINAL_ID"

func newInitCmd(a *app) *cobra.Command {
	var fresh bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up this repository for rotor",
		Long: "Set up this repository for rotor. Safe to run again: it only adds what is missing and brings\n" +
			"rotor's skills up to date.\n\n" +
			"Writes a commented rotor.toml if there is none, with verify set to the justfile's lint and\n" +
			"test recipes (through `nix develop -c` when just isn't on PATH but flake.nix is there), or\n" +
			"left unset with a warning; with a rotor.toml, warns when its verify commands won't run.\n" +
			"Adds .claude/settings.local.json and the skills to .gitignore, writes the rotor-mgmt,\n" +
			"rotor-planner and rotor-director skills under .claude/skills/ when they are missing or differ from this rotor's\n" +
			"(rotor owns them: put project rules in AGENTS.md; a symlinked skill is left alone, and one git\n" +
			"still tracks gets the git rm --cached command to untrack it, which init never runs), installs a Claude\n" +
			"Code SessionStart hook in .claude/settings.local.json that records the mgmt and planner sessions\n" +
			"(rotor role session), lists the project's data directory\n" +
			"($XDG_DATA_HOME/rotor/projects/<project>/, where its jobs and rotor's state live) in that file's\n" +
			"permissions.additionalDirectories, finds the project's herdr space, and makes sure the mgmt,\n" +
			"planner and board terminals run in their own tabs, first in the space in that order. mgmt and the\n" +
			"planner get $ROTOR_JOBS, the data directory's jobs/; every terminal gets $ROTOR_PROJECT when it\n" +
			"is set. Without the herdr app it skips the space and tabs.\n\n" +
			"The space is the one recorded in the project's data directory (state/app.json). If that is\n" +
			"gone, or none is recorded, and init runs in a space with a single tab whose folder is this\n" +
			"checkout (or unset), it uses the\n" +
			"current space and keeps that tab after the role tabs; otherwise it creates a new space.\n\n" +
			"A running role terminal is left alone. When init starts mgmt or the planner again (it exited,\n" +
			"herdr restarted), it resumes the session the role last ran with its resume command (by default\n" +
			"claude --resume <id>, while its command is the default claude) if that session's transcript\n" +
			"still exists, and otherwise runs its command. --fresh always runs the command.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			root, err := a.root(ctx)
			if err != nil {
				return err
			}
			// A rotor.toml that doesn't load is setup's to report.
			if cfg, err := a.load(ctx); err == nil {
				if err := checkHome(cfg); err != nil {
					return err
				}
			}
			socket, err := hc.SocketPath()
			if err != nil {
				return err
			}
			self, err := os.Executable()
			if err != nil {
				return fmt.Errorf("find the rotor binary for the board: %w", err)
			}
			in := &setup.Init{
				Root:  root,
				Board: []string{self},
				Core:  hc.New(socket),
				App:   &herdrapp.CLI{},
				Out:   a.stdout,
				Self:  os.Getenv(envTerminalID),

				LookPath: exec.LookPath,
				Recipes:  doctor.JustRecipes,
				Tracked:  doctor.GitFiles(a.git),

				Transcript: cost.Find,
				Fresh:      fresh,
			}
			return in.Run(ctx)
		},
	}
	cmd.Flags().BoolVar(&fresh, "fresh", false, "start mgmt and the planner with new sessions instead of resuming the recorded ones")
	return cmd
}
