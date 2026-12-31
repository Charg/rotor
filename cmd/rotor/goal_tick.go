package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/ticket"
)

func newGoalTickCmd(a *app) *cobra.Command {
	var transcript, fork bool
	cmd := &cobra.Command{
		Use:   "tick <slug> <n>",
		Short: "Show a goal director's tick: its log, its transcript (--transcript), or fork it to question it (--fork)",
		Long: "Show goal <slug>'s collected tick <n> (state/director/<slug>/ticks/): its triggers, measure\n" +
			"before and after, cost and session, summary, the actions it reported with their reasons and\n" +
			"the commands the log has that it didn't report. --transcript prints the tick's Claude Code\n" +
			"transcript instead (a running tick's too): each turn, the agent's text and one line per tool\n" +
			"call. --fork opens claude --resume <session> --fork-session in tab f-<slug>-<n> to question\n" +
			"the tick without touching it; the fork's cost counts to the goal (only a person forks).",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := args[0]
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 {
				return fmt.Errorf("invalid tick %q: want its number, e.g. 3", args[1])
			}
			if transcript && fork {
				return fmt.Errorf("--transcript and --fork: choose one")
			}
			if fork {
				if err := action.PersonOnly(os.Getenv, "fork a director tick"); err != nil {
					return err
				}
				cfg, err := a.open(cmd.Context())
				if err != nil {
					return err
				}
				prim, err := cfg.ForRepo("")
				if err != nil {
					return err
				}
				core, err := newCore(cmd.Context())
				if err != nil {
					return err
				}
				res, err := action.ForkTick(cmd.Context(), action.Shape{
					Config: prim, App: newApp(), Core: core, Data: cfg.Data, Transcript: cost.Find,
				}, ticket.Human, slug, n)
				if err != nil {
					return err
				}
				fmt.Fprintln(a.stdout, res)
				return nil
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			if transcript {
				return action.TickTranscript(data, slug, n, nil, a.stdout)
			}
			l, err := action.GoalTick(data, slug, n)
			if err != nil {
				return err
			}
			printTick(a.stdout, l)
			return nil
		},
	}
	cmd.Flags().BoolVar(&transcript, "transcript", false, "print the tick's transcript: turns and one line per tool call")
	cmd.Flags().BoolVar(&fork, "fork", false, "open a fork of the tick's session in a tab to question it")
	return cmd
}

// printTick prints a collected tick's log for a person.
func printTick(w io.Writer, l director.TickLog) {
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "%-10s %s\n", k+":", v)
		}
	}
	fmt.Fprintf(w, "tick %d: %s\n", l.N, l.State)
	var trig []string
	for _, t := range l.Triggers {
		trig = append(trig, t.String())
	}
	line("triggers", strings.Join(trig, ", "))
	if l.MeasureBefore != nil || l.MeasureAfter != nil {
		pt := func(p *goal.Point) string {
			if p == nil {
				return "-"
			}
			return p.String()
		}
		line("measure", pt(l.MeasureBefore)+" → "+pt(l.MeasureAfter))
	}
	c := action.Dollars(float64(int64(l.Cost*100+0.5)) / 100)
	if l.CostErr != "" {
		c = "unknown: " + l.CostErr
	}
	line("cost", c)
	line("session", l.Session)
	line("summary", l.Summary)
	line("checkpoint", l.Checkpoint)
	for _, d := range l.Actions {
		line("action", strings.TrimSpace(d.Command+" "+d.Job)+": "+d.Reason)
	}
	for _, u := range l.Unreported {
		line("unreported", strings.TrimSpace(u.Command+" "+u.Job))
	}
	for _, n := range l.Notes {
		line("note", n.ID+": "+n.Response)
	}
	line("problem", l.Problem)
}
