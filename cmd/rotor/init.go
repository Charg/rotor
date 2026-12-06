package main

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/setup"
)

// envTerminalID is the core address of the terminal a command runs in, set by herdr.
const envTerminalID = "HC_TERMINAL_ID"

func newInitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Set up this repository for rotor",
		Long: "Set up this repository for rotor. Safe to run again: it only adds what is missing.\n\n" +
			"Writes a commented rotor.toml if there is none, with verify set to the justfile's lint and\n" +
			"test recipes (through `nix develop -c` when just isn't on PATH but flake.nix is there), or\n" +
			"left unset with a warning; with a rotor.toml, warns when its verify commands won't run.\n" +
			"Adds .rotor/ and .scratch/ to .gitignore, installs the rotor-mgmt and rotor-planner skills\n" +
			"under .claude/skills/ unless the project has them, finds the project's herdr space, and makes sure the mgmt, planner and board\n" +
			"terminals run in their own tabs, first in the space in that order. Without the herdr app it\n" +
			"skips the space and tabs.\n\n" +
			"The space is the one recorded in .rotor/app.json. If that is gone, or none is recorded, and\n" +
			"init runs in a space with a single tab whose folder is this checkout (or unset), it uses the\n" +
			"current space and keeps that tab after the role tabs; otherwise it creates a new space.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			root, err := a.root(ctx)
			if err != nil {
				return err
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
			}
			return in.Run(ctx)
		},
	}
}
