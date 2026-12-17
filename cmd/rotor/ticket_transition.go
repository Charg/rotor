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
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

// envJob names the one job a job's worker may act on (dispatch.EnvJob). Its presence marks the
// caller as that job's worker.
const envJob = "ROTOR_JOB"

func addTransitionCmds(parent *cobra.Command, a *app) {
	parent.AddCommand(newTicketReadyCmd(a), newTicketDoneCmd(a), newTicketLogCmd(a))
}

// caller returns who is running the command: with $ROTOR_JOB set (non-empty) a job's
// worker (see jobScope), with $ROTOR_ROLE=director a goal director's tick (role.Director),
// otherwise a human.
func caller() (ticket.Actor, error) {
	serial, err := jobScope()
	if err != nil {
		return "", err
	}
	if serial != 0 {
		return ticket.Worker, nil
	}
	if os.Getenv(role.Env) == role.Director {
		return ticket.Director, nil
	}
	return ticket.Human, nil
}

// directorTick returns the goal and tick of a goal director's tick ($ROTOR_GOAL, $ROTOR_TICK)
// when actor is ticket.Director, and "", 0 for anyone else. A director with either unset or
// malformed is refused: everything it does is logged against them.
func directorTick(actor ticket.Actor) (string, int, error) {
	if actor != ticket.Director {
		return "", 0, nil
	}
	g := os.Getenv(role.GoalEnv)
	if g == "" {
		return "", 0, fmt.Errorf("$%s is %s but $%s is not set", role.Env, role.Director, role.GoalEnv)
	}
	n, err := strconv.Atoi(os.Getenv(role.TickEnv))
	if err != nil || n < 1 {
		return "", 0, fmt.Errorf("$%s is %s but $%s is %q, not a tick number", role.Env, role.Director, role.TickEnv, os.Getenv(role.TickEnv))
	}
	return g, n, nil
}

// setEventSource stamps the director's goal and tick on every event this command appends
// (events.SetSource) when the caller is a goal director's tick, and clears any stamp otherwise. A
// director with $ROTOR_GOAL or $ROTOR_TICK unset or malformed is refused: nothing it does may go
// unattributed. A malformed $ROTOR_JOB is left for the command to report.
func setEventSource() error {
	events.SetSource(events.Source{})
	actor, err := caller()
	if err != nil {
		return nil
	}
	g, n, err := directorTick(actor)
	if err != nil {
		return err
	}
	events.SetSource(events.Source{Goal: g, Tick: n})
	return nil
}

// act runs a human action on ticket id as the caller, refusing a job's worker that targets
// another job's ticket, and prints the transition it made.
func (a *app) act(cmd *cobra.Command, id ticket.ID, do func(data string, actor ticket.Actor) (events.Event, error)) error {
	actor, err := caller()
	if err != nil {
		return err
	}
	if serial, err := jobScope(); err != nil {
		return err
	} else if serial != 0 && serial != id.Job {
		return fmt.Errorf("worker for job %s may not act on ticket %s", job.FormatSerial(serial), id)
	}
	data, err := a.data(cmd.Context())
	if err != nil {
		return err
	}
	if err := directorMay(data, id.Job, action.VerbEdit); err != nil {
		return err
	}
	ev, err := do(data, actor)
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
		Short: "Mark one draft ticket ready (rotor job ready readies a job with all its draft tickets)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			return a.act(cmd, id, func(data string, actor ticket.Actor) (events.Event, error) {
				return action.Ready(data, actor, id)
			})
		},
	}
}

func newTicketDoneCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "done <NN>",
		Short: "Job worker only: check off a ticket of $ROTOR_JOB once its commit is on the job branch",
		Long: `Check off ticket <NN> of the job in $ROTOR_JOB: move it from ready to done. rotor refuses
unless the job is in progress and a commit on the job's branch carries the trailer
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
			root, data, err := a.dirs(cmd.Context())
			if err != nil {
				return err
			}
			ev, err := job.TicketDone(cmd.Context(), a.git, root, data, serial, n)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
}

// jobScope returns the serial in $ROTOR_JOB, or 0 when it is not set.
func jobScope() (int, error) {
	v := os.Getenv(envJob)
	if v == "" {
		return 0, nil
	}
	serial, err := job.ParseSerial(v)
	if err != nil {
		return 0, fmt.Errorf("$%s: %w", envJob, err)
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
			return 0, fmt.Errorf("worker for job %s may not act on ticket %s", job.FormatSerial(serial), id)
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
