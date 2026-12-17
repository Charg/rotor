package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

func newGoalDoneCmd(a *app) *cobra.Command {
	var summary string
	cmd := a.goalMove("done <slug>", "Director only: declare an active goal met (confirm, or done when done = director)",
		"The director's call that the goal is met: with done = confirm it proposes done (confirm) for a\n"+
			"person to accept or reopen, with done = director it closes the goal. With a measure set, the\n"+
			"last measure must meet done_when. Only the director may: anyone else is refused.",
		func() error { return nil },
		func(data string, actor ticket.Actor, slug string) (events.Event, error) {
			return action.DoneGoal(data, actor, slug, summary)
		})
	cmd.Flags().StringVar(&summary, "summary", "", "why the goal is met (recorded in the event log)")
	return cmd
}

func newGoalAcceptCmd(a *app) *cobra.Command {
	return a.goalMove("accept <slug>", "Person only: accept a goal the director proposed done",
		"Accept a goal in confirm: it moves to done. With a measure set, the last measure must still\n"+
			"meet done_when. Only a person accepts a goal.",
		personOnly("accept a goal"), action.AcceptGoal)
}

func newGoalReopenCmd(a *app) *cobra.Command {
	var note string
	cmd := a.goalMove("reopen <slug> --note <text>", "Person only: send a goal proposed done back to its director, with a note",
		"Reopen a goal in confirm: it moves back to active, and the note (required) is appended to\n"+
			"its steering.md for the director's next tick. Only a person reopens a goal.",
		personOnly("reopen a goal"),
		func(data string, actor ticket.Actor, slug string) (events.Event, error) {
			return action.ReopenGoal(data, actor, slug, note)
		})
	cmd.Flags().StringVar(&note, "note", "", "what is still missing (required; appended to steering.md)")
	return cmd
}

func newGoalAbandonCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "abandon <slug>",
		Short: "Person only: give a goal up; its ready jobs are parked or failed, running ones finish",
		Long: "Abandon a goal: no more director ticks. Its ready jobs never dispatched go back to draft;\n" +
			"ready jobs dispatched before are failed (\"goal abandoned\", branch kept). Its draft, running\n" +
			"and merging jobs are left alone. Only a person abandons a goal.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.PersonOnly(os.Getenv, "abandon a goal"); err != nil {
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
			res, err := action.AbandonGoal(data, actor, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res)
			return nil
		},
	}
}
