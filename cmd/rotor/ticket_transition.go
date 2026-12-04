package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// envJob names the one job a job's worker may act on (dispatch.EnvJob). Its presence marks the
// caller as that job's worker. envFeature is its name before the rename (dispatch.EnvFeature),
// read when envJob is not set.
const (
	envJob     = "ROTOR_JOB"
	envFeature = "ROTOR_FEATURE"
)

func addTransitionCmds(parent *cobra.Command, a *app) {
	parent.AddCommand(newTicketReadyCmd(a), newTicketDoneCmd(a), newTicketLogCmd(a))
}

// caller returns who is running the command: with $ROTOR_JOB (or $ROTOR_FEATURE) set (non-empty) a job's
// worker (see jobScope), otherwise a human.
func caller() (ticket.Actor, error) {
	serial, err := jobScope()
	if err != nil {
		return "", err
	}
	if serial != 0 {
		return ticket.Worker, nil
	}
	return ticket.Human, nil
}

// act runs a human action on ticket id as the caller, refusing a job's worker that targets
// another job's ticket, and prints the transition it made.
func (a *app) act(cmd *cobra.Command, id ticket.ID, do func(root string, actor ticket.Actor) (events.Event, error)) error {
	actor, err := caller()
	if err != nil {
		return err
	}
	if serial, err := jobScope(); err != nil {
		return err
	} else if serial != 0 && serial != id.Job {
		return fmt.Errorf("worker for feature %s may not act on ticket %s", job.FormatSerial(serial), id)
	}
	root, err := a.root(cmd.Context())
	if err != nil {
		return err
	}
	ev, err := do(root, actor)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
	return nil
}

func idArg(args []string) (ticket.ID, error) { return ticket.ParseID(args[0]) }

func newTicketReadyCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ready <id>",
		Short: "Mark one draft ticket ready (rotor feature ready readies a feature with all its draft tickets)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			return a.act(cmd, id, func(root string, actor ticket.Actor) (events.Event, error) {
				return action.Ready(root, actor, id)
			})
		},
	}
}

func newTicketDoneCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "done <NN>",
		Short: "Feature worker only: check off a ticket of $ROTOR_JOB once its commit is on the feature branch",
		Long: `Check off ticket <NN> of the feature in $ROTOR_JOB: move it from ready to done. rotor refuses
unless the feature is in progress and a commit on the feature's branch carries the trailer
"Rotor-Ticket: <NNNNN>/<NN>".`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := jobScope()
			if err != nil {
				return err
			}
			if serial == 0 {
				return fmt.Errorf("worker-only command: $%s is not set", envJob)
			}
			n, err := jobTicket(serial, args[0])
			if err != nil {
				return err
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			ev, err := job.TicketDone(cmd.Context(), a.git, root, serial, n)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
}

// jobScope returns the serial in $ROTOR_JOB (else $ROTOR_FEATURE), or 0 when neither is set.
func jobScope() (int, error) {
	name := envJob
	v := os.Getenv(envJob)
	if v == "" {
		name, v = envFeature, os.Getenv(envFeature)
	}
	if v == "" {
		return 0, nil
	}
	serial, err := job.ParseSerial(v)
	if err != nil {
		return 0, fmt.Errorf("$%s: %w", name, err)
	}
	return serial, nil
}

// jobTicket parses a ticket of job serial: its number NN, or its full ID <NNNNN>/<NN>,
// which must be in that job.
func jobTicket(serial int, arg string) (int, error) {
	if strings.Contains(arg, "/") {
		id, err := ticket.ParseID(arg)
		if err != nil {
			return 0, err
		}
		if id.Job != serial {
			return 0, fmt.Errorf("worker for feature %s may not act on ticket %s", job.FormatSerial(serial), id)
		}
		return id.Number, nil
	}
	n, err := strconv.Atoi(arg)
	if err != nil || n < 1 || n > 99 {
		return 0, fmt.Errorf("invalid ticket number %q: want <NN>", arg)
	}
	return n, nil
}

func nonEmpty(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("empty %s", what)
	}
	return s, nil
}
