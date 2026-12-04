package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
)

func newReapCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "reap <NNNNN>",
		Short: "Remove a job's terminals, tabs, worktree and local branch",
		Long: "Remove a job's terminals (worker and graders), tabs, worktree (uncommitted changes included)\n" +
			"and local branch. The job's status is left as it is. An active job is refused unless --force.\n" +
			"A running board holds the lock this needs: reap from the board instead (key D).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := jobArg(args)
			if err != nil {
				return err
			}
			d, release, err := a.dispatcher(cmd.Context())
			if err != nil {
				return err
			}
			defer release()
			_, text, err := action.Reap(cmd.Context(), d, id.Job, force)
			if text != "" {
				fmt.Fprintln(a.stdout, text)
			}
			if err != nil {
				return fmt.Errorf("reap %s: %w", id, err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "reap an active job, stopping its worker")
	return cmd
}
