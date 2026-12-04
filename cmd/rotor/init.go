package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/setup"
)

func newInitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Set up this repository for rotor",
		Long: "Set up this repository for rotor. Safe to run again: it only adds what is missing.\n\n" +
			"Writes a commented rotor.toml if there is none, adds .rotor/ and .scratch/ to .gitignore,\n" +
			"installs the rotor-mgmt and rotor-planner skills under .claude/skills/ unless the project\n" +
			"has them, finds or creates the project's herdr space, and makes sure the mgmt, planner and\n" +
			"board terminals run in their own tabs, first in the space in that order. Without the herdr\n" +
			"app it skips the space and tabs.",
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
			}
			return in.Run(ctx)
		},
	}
}
