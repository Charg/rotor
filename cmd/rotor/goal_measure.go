package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/dispatch"
)

func newGoalMeasureCmd(a *app) *cobra.Command {
	var run bool
	cmd := &cobra.Command{
		Use:   "measure <slug>",
		Short: "Run a goal's measure at the default branch's head, in a terminal of its own",
		Long: "Start goal <slug>'s measure (measure.command in goal.md) in tab m-<slug>: a worktree of the\n" +
			"measure repo detached at its default branch's head, setup and teardown around it unless\n" +
			"measure.hooks is false, the command bounded by measure.timeout (default 15m). Its output's\n" +
			"last line, {\"passing\":N,\"total\":M} or a number, is appended to the goal's measure history;\n" +
			"a crash, a timeout or other output is an err point. A running measure is never started twice.\n" +
			"--run is what the terminal runs: the measure itself, here.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			m := director.Measurer{D: &dispatch.Dispatcher{Config: cfg, Git: a.git}}
			if run { // the measure itself needs no core or app
				p, err := action.RunGoalMeasure(cmd.Context(), m, args[0], a.stdout)
				if err != nil {
					return err
				}
				if p.Err != "" {
					return fmt.Errorf("goal %s: measure failed: %s", args[0], p.Err)
				}
				return nil
			}
			if m.D.Core, err = newCore(cmd.Context()); err != nil {
				return err
			}
			m.D.App = newApp()
			rec, err := action.MeasureGoal(cmd.Context(), m, args[0])
			if err != nil {
				return err
			}
			where := "tab " + director.MeasureTab(args[0])
			if rec.Tab == "" {
				where = "headless"
			}
			fmt.Fprintf(a.stdout, "goal %s: measuring %s in terminal %s (%s)\n", args[0], shortSHA(rec.Head), rec.Terminal, where)
			return nil
		},
	}
	cmd.Flags().BoolVar(&run, "run", false, "run the measure here (what its terminal runs)")
	return cmd
}
