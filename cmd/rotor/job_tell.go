package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

func newJobTellCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "tell <NNNNN> <message>",
		Short: "Send a message to a job's worker, even while it works",
		Long: `Send a message to a running job's worker to steer it: typed into its terminal when it is
idle, or put in the job's inbox when it is working, which the worker's hooks hand over at its next
tool call (or when it tries to end its turn). A job with no live worker gets it as waiting feedback
for the next worker. It prints typed, queued or gone, and logs the message in the job's log.

For a person, mgmt or a goal director (on jobs it created): a job's worker or grader can't run it.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.TellerOnly(os.Getenv); err != nil {
				return err
			}
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			actor, err := caller()
			if err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			if err := directorMay(data, serial, action.VerbTell); err != nil {
				return err
			}
			core, err := newCore(cmd.Context())
			if err != nil {
				return err
			}
			from := action.TellFromPerson
			switch {
			case actor == ticket.Director:
				from = action.TellFromDirector
			case os.Getenv(role.Env) == hc.RoleMgmt:
				from = action.TellFromMgmt
			}
			res, err := action.TellJob(cmd.Context(), data, core, actor, serial, from, args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s\n", job.FormatSerial(serial), res)
			return nil
		},
	}
}
