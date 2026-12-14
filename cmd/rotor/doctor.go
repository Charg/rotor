package main

import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

func newDoctorCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check that rotor can run here",
		Long: "Check the herdr core and app, git, gh, rotor.toml and its agent and verify commands (each\n" +
			"program is on PATH and a `just <recipe>` recipe exists). Each check prints ok, warn or FAIL\n" +
			"with a fix; the exit status is non-zero if any check fails. Changes nothing. In a project of several\n" +
			"repos (project.toml) it checks each repo under its name and warns for whole-project keys a repo's\n" +
			"rotor.toml sets.\n" +
			"The first line is rotor's version.\n" +
			"Refuses to run while any ticket is still in the per-ticket lifecycle rotor no longer runs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Outside a repository there are no tickets: the git check reports that.
			if cfg, err := a.load(cmd.Context()); err == nil {
				err := ticket.CheckLegacyAt(cfg.Data)
				if _, ok := errors.AsType[*ticket.LegacyError](err); ok {
					return err
				}
			}
			fmt.Fprintln(a.stdout, "rotor", Version())
			d := &doctor.Doctor{
				Dir:      a.dir,
				Git:      a.git,
				Socket:   hc.SocketPath,
				Core:     func(path string) doctor.Core { return hc.New(path) },
				App:      &herdrapp.CLI{},
				GH:       doctor.GHCLI{},
				LookPath: exec.LookPath,
				Recipes:  doctor.JustRecipes,
			}
			rs := d.Run(cmd.Context())
			doctor.Print(a.stdout, rs)
			if doctor.Failed(rs) {
				return errors.New("doctor: some checks failed")
			}
			return nil
		},
	}
}
