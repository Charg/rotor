package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/ticket"
)

// gradePoll is how often `rotor grade --wait` takes the next step (a seam for tests).
var gradePoll = 2 * time.Second

func newGradeCmd(a *app) *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "grade <NNNNN>",
		Short: "Take the next grading step on a submitted feature",
		Long: "Take the next grading step on a feature in grading: start a grader per ticket, each in a tab of the\n" +
			"feature's worktree, collect the verdicts of those that finished (" + grade.VerdictDir + "/<NNNNN>-<NN>.json),\n" +
			"and once every ticket has one act on the combined verdict.\n" +
			"The board's reconciler does this by itself; --wait keeps stepping until the feature leaves grading.",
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
			g := &grade.Grader{D: d}
			for {
				detail, err := g.Grade(cmd.Context(), id)
				if err != nil {
					return fmt.Errorf("grade %s: %w", id, err)
				}
				if detail != "" {
					fmt.Fprintf(a.stdout, "%s: %s\n", id, detail)
					if err := events.Append(d.Config.Root, events.Event{
						Ticket: id.String(), Actor: string(ticket.Rotor), Detail: "grade: " + detail,
					}); err != nil {
						return err
					}
				}
				f, err := feature.Find(d.Config.Root, id.Feature)
				if err != nil {
					return err
				}
				if f.Status != ticket.Grading {
					fmt.Fprintf(a.stdout, "%s: grading → %s\n", id, f.Status)
					return nil
				}
				if !wait {
					if detail == "" {
						fmt.Fprintf(a.stdout, "%s: grader still at it\n", id)
					}
					return nil
				}
				if err := sleepCtx(cmd.Context(), gradePoll); err != nil {
					return err
				}
			}
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "keep stepping until the feature leaves grading")
	cmd.AddCommand(newGradeVerifyCmd(a))
	return cmd
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
