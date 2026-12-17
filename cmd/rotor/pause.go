package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/ticket"
)

func newPauseCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "pause",
		Short: "Stop the reconciler starting agents; running work goes on",
		Long: "Stop the board's reconciler starting agents: no dispatch, redispatch or grader. Reaping, merge\n" +
			"watching, answers and escalations go on, so running work isn't stranded. The board shows PAUSED and\n" +
			"whether an action is still finishing, so you know when quitting is safe. Works while a board runs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.pauseOrResume(cmd, action.Pause)
		},
	}
}

func newResumeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "resume",
		Short: "Let the reconciler start agents again after rotor pause or an account hold (rotor limit)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.pauseOrResume(cmd, action.Resume)
		},
	}
}

// pauseOrResume runs action.Pause or action.Resume for a person. It takes no lock: it only sets
// the flag the board's reconciler reads.
func (a *app) pauseOrResume(cmd *cobra.Command, do func(data, by string, now time.Time) (string, error)) error {
	actor, err := caller()
	if err != nil {
		return err
	}
	if actor != ticket.Human {
		return errors.New("workers may not pause or resume rotor")
	}
	data, err := a.data(cmd.Context())
	if err != nil {
		return err
	}
	text, err := do(data, action.Pauser(), time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintln(a.stdout, text)
	return nil
}
