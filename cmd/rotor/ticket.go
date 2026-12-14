package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

func newTicketCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ticket",
		Short: "Inspect tickets, the items of a job's checklist",
	}
	group(cmd)
	cmd.AddCommand(newTicketLsCmd(a), newTicketShowCmd(a))
	addTransitionCmds(cmd, a)
	return cmd
}

// group makes cmd a command group that fails on an unknown subcommand, such as one an older rotor
// had (rotor ticket submit), instead of printing its help and exiting 0.
func group(cmd *cobra.Command) {
	cmd.Args = cobra.NoArgs
	cmd.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
}

// ticketJSON is the stable machine-readable form of a ticket.
type ticketJSON struct {
	ID        ticket.ID     `json:"id"`
	Job       string        `json:"feature"`
	Slug      string        `json:"slug"`
	Title     string        `json:"title"`
	Status    ticket.Status `json:"status"`
	BlockedBy []ticket.ID   `json:"blocked_by"`
	Touches   []string      `json:"touches"`
	Path      string        `json:"path"`
	// RaisedBy and RaisedBranch are set on a concern.
	RaisedBy     string `json:"raised_by,omitempty"`
	RaisedBranch string `json:"raised_branch,omitempty"`
}

func toJSON(t *ticket.Ticket) ticketJSON {
	return ticketJSON{
		ID: t.ID, Job: t.JobSlug, Slug: t.Slug, Title: t.Title, Status: t.Status,
		BlockedBy: nonNil(t.BlockedBy), Touches: nonNil(t.Touches), Path: t.Path,
		RaisedBy: t.RaisedBy, RaisedBranch: t.RaisedBranch,
	}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func newTicketLsCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List tickets",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, store, err := a.project(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				out := make([]ticketJSON, len(store.Tickets))
				for i, t := range store.Tickets {
					out[i] = toJSON(t)
				}
				enc := json.NewEncoder(a.stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(out)
			}
			if len(store.Tickets) == 0 {
				fmt.Fprintln(a.stderr, "no tickets under", store.Data+"/"+home.Jobs)
				return nil
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATUS\tTITLE\tBLOCKED BY")
			for _, t := range store.Tickets {
				blockers := make([]string, len(t.BlockedBy))
				for i, b := range t.BlockedBy {
					blockers[i] = b.String()
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", t.ID, t.Status, t.Title, strings.Join(blockers, ","))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newTicketShowCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Print one ticket",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := ticket.ParseID(args[0])
			if err != nil {
				return err
			}
			_, store, err := a.project(cmd.Context())
			if err != nil {
				return err
			}
			t := store.Get(id)
			if t == nil {
				return fmt.Errorf("no ticket %s", id)
			}
			if asJSON {
				enc := json.NewEncoder(a.stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(toJSON(t))
			}
			data, err := t.Marshal()
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "# %s\n", t.Path)
			if pr := prText(store.Data, id.Job, ""); pr != "" {
				fmt.Fprintf(a.stdout, "# pr: %s\n", pr)
			}
			_, err = a.stdout.Write(data)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}
