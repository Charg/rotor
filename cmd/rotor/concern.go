package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/concern"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// envGrading names the ticket a grader judges (grade.EnvGrading). Its presence marks the caller
// as that grader for rotor concern; it grants nothing else.
const envGrading = "ROTOR_GRADING"

// graderActor is the event-log actor of a concern a grader raises.
const graderActor ticket.Actor = "grader"

func newConcernCmd(a *app) *cobra.Command {
	var bodyFile, on string
	var touches []string
	cmd := &cobra.Command{
		Use:   `concern "<title>"`,
		Short: "Raise a concern outside your scope into the project's inbox, and carry on",
		Long: `Raise something worth doing outside the scope of your work (a bug, debt, a missing piece) as a
draft ticket in the project's concern inbox, and carry on with your work. rotor creates the inbox
feature on first use, records who raised the concern from $ROTOR_FEATURE, $ROTOR_TICKET or
$ROTOR_GRADING (never from arguments) with their branch, and tells mgmt. The inbox is never readied
or dispatched: mgmt groups concerns into features with a person and resolves them.

Use rotor feature ask instead when you can't continue without a decision.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			req, err := raiser(root, on)
			if err != nil {
				return err
			}
			if req.Title, err = nonEmpty("concern title", args[0]); err != nil {
				return err
			}
			req.Touches = touches
			if bodyFile != "" {
				if req.Body, err = readBody(cmd.InOrStdin(), bodyFile); err != nil {
					return err
				}
			}
			c, err := concern.Raise(root, req)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "concern %s raised: %s\n", c.ID, c.Path)
			return nil
		},
	}
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "a file holding the concern's description (- for stdin)")
	cmd.Flags().StringVar(&on, "ticket", "", "the ticket (<NN> of your feature) you were on when you found it")
	cmd.Flags().StringArrayVar(&touches, "touches", nil, "a glob of the files the concern touches (repeatable)")
	cmd.AddCommand(newConcernLsCmd(a), newConcernResolveCmd(a))
	return cmd
}

func readBody(stdin io.Reader, path string) (string, error) {
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(stdin)
	} else {
		b, err = os.ReadFile(path)
	}
	return string(b), err
}

// raiser returns a concern request filled in with who is raising it, taken from the environment:
// a feature's worker ($ROTOR_FEATURE, plus --ticket within that feature), a ticket's worker
// ($ROTOR_TICKET) or a grader ($ROTOR_GRADING), each with its branch from the record in root. A
// worker or grader may repeat its own ticket with --ticket but not name another. Anyone else is a
// person, who may name any feature or ticket.
func raiser(root, on string) (concern.Request, error) {
	if v := os.Getenv(envTicket); v != "" {
		id, err := ticket.ParseID(v)
		if err != nil {
			return concern.Request{}, fmt.Errorf("$%s: %w", envTicket, err)
		}
		return ownTicket(root, id, on, ticket.Worker)
	}
	serial, err := featureScope()
	if err != nil {
		return concern.Request{}, err
	}
	if serial != 0 {
		f, err := feature.Find(root, serial)
		if err != nil {
			return concern.Request{}, err
		}
		req := concern.Request{RaisedBy: f.ID(), Branch: f.Branch, Actor: ticket.Worker}
		if on != "" {
			n, err := featureTicket(serial, on)
			if err != nil {
				return concern.Request{}, err
			}
			if f.Ticket(n) == nil {
				return concern.Request{}, fmt.Errorf("feature %s: no ticket %02d", f.ID(), n)
			}
			req.RaisedBy = ticket.ID{Feature: serial, Number: n}.String()
		}
		return req, nil
	}
	if v := os.Getenv(envGrading); v != "" {
		id, err := ticket.ParseID(v)
		if err != nil {
			return concern.Request{}, fmt.Errorf("$%s: %w", envGrading, err)
		}
		return ownTicket(root, id, on, graderActor)
	}
	req := concern.Request{Actor: ticket.Human}
	if on != "" {
		if id, err := ticket.ParseID(on); err == nil {
			req.RaisedBy = id.String()
		} else if serial, err := feature.ParseSerial(on); err == nil {
			req.RaisedBy = feature.FormatSerial(serial)
		} else {
			return concern.Request{}, fmt.Errorf("invalid --ticket %q: want <NNNNN>/<NN> or <NNNNN>", on)
		}
	}
	return req, nil
}

// ownTicket is the request of an agent scoped to ticket id: raised by id, on the ticket's branch
// (or its feature's, for a feature's ticket). on may only repeat id.
func ownTicket(root string, id ticket.ID, on string, actor ticket.Actor) (concern.Request, error) {
	if on != "" {
		n, err := featureTicket(id.Feature, on)
		if err != nil {
			return concern.Request{}, err
		}
		if n != id.Number {
			return concern.Request{}, fmt.Errorf("%s for %s may not raise a concern for ticket %s",
				actor, id, ticket.ID{Feature: id.Feature, Number: n})
		}
	}
	t, err := ticket.Find(root, id)
	if err != nil {
		return concern.Request{}, err
	}
	branch := t.Branch
	if branch == "" {
		if f, err := feature.Find(root, id.Feature); err == nil {
			branch = f.Branch
		}
	}
	return concern.Request{RaisedBy: id.String(), Branch: branch, Actor: actor}, nil
}

// inbox loads the project's concern inbox, or nil when nothing has been raised.
func (a *app) inbox(ctx context.Context) (*feature.Feature, error) {
	store, err := a.features(ctx)
	if err != nil {
		return nil, err
	}
	return concern.Inbox(store), nil
}

func newConcernLsCmd(a *app) *cobra.Command {
	var asJSON, all bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List open concerns",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			inbox, err := a.inbox(cmd.Context())
			if err != nil {
				return err
			}
			list := concern.Open(inbox)
			if all && inbox != nil {
				list = inbox.Tickets
			}
			if asJSON {
				out := make([]ticketJSON, len(list))
				for i, t := range list {
					out[i] = toJSON(t)
				}
				return a.printJSON(out)
			}
			if len(list) == 0 {
				fmt.Fprintln(a.stderr, "no open concerns")
				return nil
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATUS\tRAISED BY\tTITLE")
			for _, t := range list {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", t.ID, t.Status, or(t.RaisedBy, "-"), t.Title)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().BoolVar(&all, "all", false, "include resolved concerns")
	return cmd
}

func newConcernResolveCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   `resolve <NN> "<note>"`,
		Short: "Mark a concern done, noting where it went (a person or mgmt only)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			actor, _, err := caller()
			if err != nil {
				return err
			}
			if os.Getenv(envGrading) != "" {
				actor = graderActor
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			n, err := concernNumber(cmd.Context(), a, args[0])
			if err != nil {
				return err
			}
			ev, err := concern.Resolve(root, actor, n, args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
}

// concernNumber parses a concern's number: NN, or its full ID, which must be in the inbox.
func concernNumber(ctx context.Context, a *app, arg string) (int, error) {
	if strings.Contains(arg, "/") {
		id, err := ticket.ParseID(arg)
		if err != nil {
			return 0, err
		}
		inbox, err := a.inbox(ctx)
		if err != nil {
			return 0, err
		}
		if inbox == nil || inbox.Serial != id.Feature {
			return 0, fmt.Errorf("%s is not a concern in the inbox", id)
		}
		return id.Number, nil
	}
	n, err := strconv.Atoi(arg)
	if err != nil || n < 1 || n > concern.Max {
		return 0, fmt.Errorf("invalid concern number %q: want <NN>", arg)
	}
	return n, nil
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
