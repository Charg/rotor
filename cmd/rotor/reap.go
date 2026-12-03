package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func newReapCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "reap <id>",
		Short: "Remove a ticket's terminal, tab, worktree and local branch",
		Long: "Remove a ticket's terminals, tabs, worktree (uncommitted changes included) and local branch.\n" +
			"The ticket's status is left as it is. An active ticket is refused unless --force.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			d, release, err := a.dispatcher(cmd.Context())
			if err != nil {
				return err
			}
			defer release()
			res, err := d.Reap(cmd.Context(), id, force)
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
	cmd.Flags().BoolVar(&force, "force", false, "reap an active ticket, stopping its worker")
	return cmd
}
