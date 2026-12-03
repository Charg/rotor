package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

func newTicketMergeCmd(a *app) *cobra.Command {
	var mergeCommit bool
	cmd := &cobra.Command{
		Use:   "merge <id>",
		Short: "Accept a review ticket: merge its branch into the default branch in the main checkout (merge_policy local)",
		Long: "Merge a review ticket's branch into the default branch, which must be checked out and clean in the\n" +
			"main checkout, and mark the ticket done; the reconciler then reaps it. The branch is fast-forwarded\n" +
			"when it can be. A branch that has diverged needs --merge-commit to be merged with a merge commit.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			actor, _, err := caller()
			if err != nil {
				return err
			}
			if actor != ticket.Human {
				return errors.New("workers may not merge tickets: a person accepts them")
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			cfg, err := config.Load(root)
			if err != nil {
				return err
			}
			res, err := action.Merge(cmd.Context(), a.git, cfg, id, mergeCommit)
			if res.Warning != "" {
				fmt.Fprintln(a.stderr, "warning:", res.Warning)
			}
			if _, ok := errors.AsType[*review.DivergedError](err); ok {
				return fmt.Errorf("%w: rerun with --merge-commit to create one", err)
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res.String())
			return nil
		},
	}
	cmd.Flags().BoolVar(&mergeCommit, "merge-commit", false, "create a merge commit when the branch can't fast-forward")
	return cmd
}
