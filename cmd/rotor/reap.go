package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
)

func newReapCmd(a *app) *cobra.Command {
	var force, deleteBranch, stale, yes bool
	cmd := &cobra.Command{
		Use:   "reap <NNNNN> [--force] [--delete-branch] | --stale [--yes] [--force]",
		Short: "Remove a job's terminals, tabs, worktree and local branch, or every stale worktree",
		Long: "Remove a job's terminals (worker and graders), tabs, worktree (uncommitted changes included)\n" +
			"and local branch. A branch with commits of its own is kept, renamed to rotor/backup/<NNNNN>\n" +
			"(rotor/backup/<NNNNN>-<sha7> when that is taken), unless the job is done or --delete-branch is\n" +
			"given. The job's status is left as it is. An active job is refused unless --force, which stops\n" +
			"its worker and still backs its branch up; give both to stop it and delete the branch.\n" +
			"A running board holds the lock this needs: reap from the board instead (key D).\n\n" +
			"With --stale, list what rotor left behind in every repo of the project: leftovers of jobs that\n" +
			"aren't active, review worktrees of jobs not in review, orphan worktrees (named like rotor's, their\n" +
			"job gone) and worktrees whose directory is gone, each safe or unsafe with the reason. It changes\n" +
			"nothing and runs beside a board. --yes removes the safe ones (teardown first; missing directories\n" +
			"are pruned) and needs the board lock; --force with --yes removes the unsafe ones too. Active jobs\n" +
			"are never touched.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			switch {
			case stale && len(args) > 0:
				return errors.New("reap takes a job or --stale, not both")
			case stale && deleteBranch:
				return errors.New("--delete-branch goes with a job, not --stale")
			case stale:
				return a.reapStale(ctx, yes, force)
			case yes:
				return errors.New("--yes goes with --stale")
			case len(args) == 0:
				return errors.New("reap needs a job (<NNNNN>) or --stale")
			}
			id, err := jobArg(args)
			if err != nil {
				return err
			}
			d, release, err := a.dispatcher(ctx)
			if err != nil {
				return err
			}
			defer release()
			_, text, err := action.Reap(ctx, d, id.Job, dispatch.ReapOptions{Active: force, DropBranch: deleteBranch})
			if text != "" {
				fmt.Fprintln(a.stdout, text)
			}
			if err != nil {
				return fmt.Errorf("reap %s: %w", id, err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "reap an active job, stopping its worker (its branch is still backed up); with --stale --yes, also remove unsafe items")
	cmd.Flags().BoolVar(&deleteBranch, "delete-branch", false, "delete a branch with commits of its own rather than back it up to rotor/backup/<NNNNN>")
	cmd.Flags().BoolVar(&stale, "stale", false, "list every stale worktree of the project (changes nothing without --yes)")
	cmd.Flags().BoolVar(&yes, "yes", false, "with --stale, remove the safe items")
	return cmd
}

// reapStale is `rotor reap --stale`: it lists what is stale and, with yes, removes it under the
// board lock (action.ReapStale). The listing takes no lock, so it runs beside a board; without a
// core it lists without terminals and says so.
func (a *app) reapStale(ctx context.Context, yes, force bool) error {
	if !yes {
		cfg, err := a.open(ctx)
		if err != nil {
			return err
		}
		var core reconcile.Terminals
		if c, err := newCore(ctx); err == nil {
			core = c
		}
		rep, err := staleReport(ctx, cfg, core, a.git)
		if err != nil {
			return err
		}
		printStale(a.stdout, rep, force)
		return nil
	}
	d, release, err := a.dispatcher(ctx)
	if err != nil {
		return err
	}
	defer release()
	rep, err := staleReport(ctx, d.Config, d.Core, d.Git)
	if err != nil {
		return err
	}
	if len(rep.Items) == 0 {
		fmt.Fprintln(a.stdout, "nothing stale")
		return nil
	}
	lines, err := action.ReapStale(ctx, d, rep, force)
	for _, l := range lines {
		fmt.Fprintln(a.stdout, l)
	}
	if err != nil {
		return fmt.Errorf("reap --stale: %w", err)
	}
	return nil
}

// staleReport runs reconcile.Stale over cfg's project and its jobs. core may be nil.
func staleReport(ctx context.Context, cfg config.Config, core reconcile.Terminals, git gitx.Git) (reconcile.StaleReport, error) {
	store, err := job.Load(cfg.Data)
	if err != nil {
		return reconcile.StaleReport{}, err
	}
	return reconcile.Stale(ctx, cfg, core, git, store)
}

// printStale lists rep by kind, each item safe or unsafe with the reason, and what --yes would do.
func printStale(w io.Writer, rep reconcile.StaleReport, force bool) {
	if rep.NoTerminals {
		fmt.Fprintln(w, "note: no herdr core: terminals are not listed or checked")
	}
	if len(rep.Items) == 0 {
		fmt.Fprintln(w, "nothing stale")
		return
	}
	unsafe := 0
	for _, k := range reconcile.StaleKinds {
		n, _ := rep.Count(k)
		if n == 0 {
			continue
		}
		fmt.Fprintf(w, "%s (%d):\n", k.Noun(n), n)
		for _, it := range rep.Items {
			if it.Kind != k {
				continue
			}
			state := "safe"
			if r := it.Unsafe(); len(r) > 0 {
				state = "unsafe: " + strings.Join(r, "; ")
				unsafe++
			}
			fmt.Fprintf(w, "  %s - %s\n", it, state)
		}
	}
	switch {
	case force || unsafe == 0:
		fmt.Fprintln(w, "Remove them with `rotor reap --stale --yes"+forceFlag(force)+"`.")
	default:
		fmt.Fprintf(w, "Remove the safe ones with `rotor reap --stale --yes` (add --force for the %d unsafe).\n", unsafe)
	}
}

func forceFlag(force bool) string {
	if force {
		return " --force"
	}
	return ""
}
