package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

func newJobMergeCmd(a *app) *cobra.Command {
	var mergeCommit bool
	cmd := &cobra.Command{
		Use:   "merge <NNNNN>",
		Short: "Accept a merging job: land its branch on the default branch in the main checkout (merge_policy local)",
		Long: "Land a merging job's branch on the default branch, which must be checked out and clean in the\n" +
			"main checkout, and mark the job done; the reconciler then reaps it.\n\n" +
			"With local_squash (rotor.toml) the branch lands as one commit, its message the PR body a PR would\n" +
			"have. Without it the branch is fast-forwarded when it can be, and a branch that has diverged needs\n" +
			"--merge-commit to be merged with a merge commit.\n\n" +
			"With local_push the default branch is first brought up to date with the remote's (refused while it\n" +
			"has commits the remote lacks), and what lands is pushed there, never forced, before the main\n" +
			"checkout moves. If the remote moves in between, nothing lands: run it again.\n\n" +
			"A conflict changes nothing; rotor sends the job back to its worker to merge the default branch in.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			return a.merge(cmd, ticket.JobID(serial), mergeCommit)
		},
	}
	cmd.Flags().BoolVar(&mergeCommit, "merge-commit", false, "create a merge commit when the branch can't fast-forward (not with local_squash)")
	return cmd
}

// merge accepts merging job id (its ticket.JobID) for a person (rotor job merge).
func (a *app) merge(cmd *cobra.Command, id ticket.ID, mergeCommit bool) error {
	actor, err := caller()
	if err != nil {
		return err
	}
	if actor != ticket.Human {
		return errors.New("workers may not merge: a person accepts the work")
	}
	cfg, err := a.open(cmd.Context())
	if err != nil {
		return err
	}
	if mergeCommit {
		f, err := job.Find(cfg.Data, id.Job)
		if err != nil {
			return err
		}
		rc, err := cfg.ForRepo(f.Repo)
		if err != nil {
			return err
		}
		if rc.LocalSquash {
			return errors.New("local_squash is on: a squash is always one commit: drop --merge-commit")
		}
	}
	res, err := action.Merge(cmd.Context(), a.git, cfg, id, mergeCommit)
	if res.Warning != "" {
		fmt.Fprintln(a.stderr, "warning:", res.Warning)
	}
	if _, ok := errors.AsType[*merge.DivergedError](err); ok {
		return fmt.Errorf("%w: rerun with --merge-commit to create one", err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(a.stdout, res.String())
	return nil
}
