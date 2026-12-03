package main

import (
	"errors"
	"os/exec"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
)

func newDoctorCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check that rotor can run here",
		Long: "Check the herdr core and app, git, gh and rotor.toml. Each check prints ok, warn or FAIL\n" +
			"with a fix; the exit status is non-zero if any check fails. Changes nothing.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := &doctor.Doctor{
				Dir:      a.dir,
				Git:      a.git,
				Socket:   hc.SocketPath,
				Core:     func(path string) doctor.Core { return hc.New(path) },
				App:      &herdrapp.CLI{},
				GH:       doctor.GHCLI{},
				LookPath: exec.LookPath,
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
