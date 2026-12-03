package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/review"
)

func newReapCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "reap <NNNNN>",
		Short: "Remove a feature's terminals, tabs, worktree and local branch",
		Long: "Remove a feature's terminals (worker and graders), tabs, worktree (uncommitted changes included)\n" +
			"and local branch. The feature's status is left as it is. An active feature is refused unless --force.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := featureArg(args)
			if err != nil {
				return err
			}
			d, release, err := a.dispatcher(cmd.Context())
			if err != nil {
				return err
			}
			defer release()
			res, err := d.Reap(cmd.Context(), id.Feature, force)
			if err == nil {
				err = review.RemovePRSnapshot(d.Config.Root, id)
			}
			var removed []string
			if len(res.Terminals) > 0 {
				removed = append(removed, "terminals "+strings.Join(res.Terminals, ", "))
			}
			if len(res.Tabs) > 0 {
				removed = append(removed, "tabs "+strings.Join(res.Tabs, ", "))
			}
			if res.Worktree != "" {
				removed = append(removed, "worktree "+res.Worktree)
			}
			if res.Branch != "" {
				removed = append(removed, "branch "+res.Branch)
			}
			if len(removed) == 0 && err == nil {
				removed = append(removed, "nothing")
			}
			if len(removed) > 0 {
				fmt.Fprintf(a.stdout, "%s: removed %s\n", id, strings.Join(removed, "; "))
			}
			if err != nil {
				return fmt.Errorf("reap %s: %w", id, err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "reap an active feature, stopping its worker")
	return cmd
}
