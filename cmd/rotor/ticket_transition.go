package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// envTicket names the one ticket a worker may act on. Its presence marks the caller as a worker.
const envTicket = "ROTOR_TICKET"

// envFeature names the one feature a feature's worker may act on (dispatch.EnvFeature). Its
// presence marks the caller as that feature's worker.
const envFeature = "ROTOR_FEATURE"

func addTransitionCmds(parent *cobra.Command, a *app) {
	parent.AddCommand(
		newTicketReadyCmd(a), newTicketFailCmd(a), newTicketRetryCmd(a), newTicketAnswerCmd(a),
		newTicketAskCmd(a), newTicketSubmitCmd(a), newTicketDoneCmd(a), newTicketLogCmd(a), newTicketFocusCmd(a),
	)
}

// caller returns who is running the command and, for a ticket's worker, its ticket. With
// $ROTOR_TICKET set (non-empty) the caller is that ticket's worker, with $ROTOR_FEATURE set a
// feature's worker (see featureScope); otherwise it's a human.
func caller() (ticket.Actor, *ticket.ID, error) {
	v := os.Getenv(envTicket)
	if v == "" {
		serial, err := featureScope()
		if err != nil {
			return "", nil, err
		}
		if serial != 0 {
			return ticket.Worker, nil, nil
		}
		return ticket.Human, nil, nil
	}
	id, err := ticket.ParseID(v)
	if err != nil {
		return "", nil, fmt.Errorf("$%s: %w", envTicket, err)
	}
	return ticket.Worker, &id, nil
}

// act runs a human action on id as the caller, refusing a worker that targets another ticket, and
// prints the transition it made.
func (a *app) act(cmd *cobra.Command, id ticket.ID, do func(root string, actor ticket.Actor) (events.Event, error)) error {
	actor, scope, err := caller()
	if err != nil {
		return err
	}
	if scope != nil && *scope != id {
		return fmt.Errorf("worker for %s may not act on ticket %s", *scope, id)
	}
	if serial, err := featureScope(); err != nil {
		return err
	} else if serial != 0 && serial != id.Feature {
		return fmt.Errorf("worker for feature %s may not act on ticket %s", feature.FormatSerial(serial), id)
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

// transition moves id from one status ("" for any) to another as the caller: the worker-only
// commands, which have no board key.
func (a *app) transition(cmd *cobra.Command, id ticket.ID, from, to ticket.Status, detail string, edit func(*ticket.Ticket) error) error {
	return a.act(cmd, id, func(root string, actor ticket.Actor) (events.Event, error) {
		_, ev, err := ticket.Transition(root, ticket.Request{ID: id, From: from, To: to, Actor: actor, Detail: detail, Edit: edit})
		return ev, err
	})
}

func idArg(args []string) (ticket.ID, error) { return ticket.ParseID(args[0]) }

func newTicketReadyCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ready <id>",
		Short: "Mark a draft ticket ready for dispatch",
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

func newTicketFailCmd(a *app) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "fail <id>",
		Short: "Mark a ticket failed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			return a.act(cmd, id, func(root string, actor ticket.Actor) (events.Event, error) {
				return action.Fail(root, actor, id, reason)
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why the ticket failed (recorded in the event log)")
	return cmd
}

func newTicketRetryCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "retry <id>",
		Short: "Send a failed ticket back to ready, resetting its attempts",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			return a.act(cmd, id, func(root string, actor ticket.Actor) (events.Event, error) {
				return action.Retry(root, actor, id)
			})
		},
	}
}

func newTicketAnswerCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "answer <id> <answer>",
		Short: "Answer a worker's question, resume the ticket and relay the answer to the worker",
		Long: `Answer a worker's question: record the answer in the ticket, move it back to in-progress and
send the answer to the worker. If the worker is busy or gone, the answer waits and the board's
reconciler delivers it (or hands it to the worker that replaces a dead one).`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			text, err := action.AnswerText(args[1])
			if err != nil {
				return err
			}
			var res action.AnswerResult
			err = a.act(cmd, id, func(root string, actor ticket.Actor) (events.Event, error) {
				if actor != ticket.Human {
					// Refuse before talking to the core; Answer would refuse too.
					return events.Event{}, ticket.Check(ticket.NeedsInput, ticket.InProgress, actor)
				}
				core, err := newCore(cmd.Context())
				if err != nil {
					fmt.Fprintln(a.stderr, "warning:", err)
					core = nil
				}
				res, err = action.Answer(cmd.Context(), root, core, actor, id, text)
				return res.Event, err
			})
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, "  "+res.String())
			return nil
		},
	}
}

func newTicketAskCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ask [<id>] <question>",
		Short: "Worker only: ask the human a question and wait for the answer",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := workerTicket(args[:len(args)-1])
			if err != nil {
				return err
			}
			text, err := nonEmpty("question", args[len(args)-1])
			if err != nil {
				return err
			}
			return a.transition(cmd, id, ticket.InProgress, ticket.NeedsInput, text, appendSection("Question", text))
		},
	}
}

func newTicketSubmitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "submit [<id>]",
		Short: "Worker only: submit the ticket for grading",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := workerTicket(args)
			if err != nil {
				return err
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			result := ticket.ResultPath(root, id)
			if _, err := os.Stat(result); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("write the result to %s before submitting", result)
				}
				return err
			}
			return a.transition(cmd, id, ticket.InProgress, ticket.Grading, "", nil)
		},
	}
}

func newTicketDoneCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "done <NN>",
		Short: "Feature worker only: check off a ticket of $ROTOR_FEATURE once its commit is on the feature branch",
		Long: `Check off ticket <NN> of the feature in $ROTOR_FEATURE: move it from ready to done. rotor refuses
unless the feature is in progress and a commit on the feature's branch carries the trailer
"Rotor-Ticket: <NNNNN>/<NN>".`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := featureScope()
			if err != nil {
				return err
			}
			if serial == 0 {
				return fmt.Errorf("worker-only command: $%s is not set", envFeature)
			}
			n, err := featureTicket(serial, args[0])
			if err != nil {
				return err
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			ev, err := feature.TicketDone(cmd.Context(), a.git, root, serial, n)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
}

// featureScope returns the serial in $ROTOR_FEATURE, or 0 when it is not set.
func featureScope() (int, error) {
	v := os.Getenv(envFeature)
	if v == "" {
		return 0, nil
	}
	serial, err := feature.ParseSerial(v)
	if err != nil {
		return 0, fmt.Errorf("$%s: %w", envFeature, err)
	}
	return serial, nil
}

// featureTicket parses a ticket of feature serial: its number NN, or its full ID <NNNNN>/<NN>,
// which must be in that feature.
func featureTicket(serial int, arg string) (int, error) {
	if strings.Contains(arg, "/") {
		id, err := ticket.ParseID(arg)
		if err != nil {
			return 0, err
		}
		if id.Feature != serial {
			return 0, fmt.Errorf("worker for feature %s may not act on ticket %s", feature.FormatSerial(serial), id)
		}
		return id.Number, nil
	}
	n, err := strconv.Atoi(arg)
	if err != nil || n < 1 || n > 99 {
		return 0, fmt.Errorf("invalid ticket number %q: want <NN>", arg)
	}
	return n, nil
}

// workerTicket returns $ROTOR_TICKET for a worker-only command. args may repeat that ID but not
// name another.
func workerTicket(args []string) (ticket.ID, error) {
	_, scope, err := caller()
	if err != nil {
		return ticket.ID{}, err
	}
	if scope == nil {
		return ticket.ID{}, fmt.Errorf("worker-only command: $%s is not set", envTicket)
	}
	if len(args) > 0 {
		id, err := ticket.ParseID(args[0])
		if err != nil {
			return ticket.ID{}, err
		}
		if id != *scope {
			return ticket.ID{}, fmt.Errorf("worker for %s may not act on ticket %s", *scope, id)
		}
	}
	return *scope, nil
}

func nonEmpty(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("empty %s", what)
	}
	return s, nil
}

func appendSection(heading, text string) func(*ticket.Ticket) error {
	return func(t *ticket.Ticket) error {
		t.AppendSection(heading, text)
		return nil
	}
}
