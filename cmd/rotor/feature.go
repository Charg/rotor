package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

func newFeatureCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "feature",
		Short: "Inspect and move features",
	}
	cmd.AddCommand(newFeatureLsCmd(a), newFeatureShowCmd(a), newFeatureReadyCmd(a), newFeatureFailCmd(a), newFeatureSubmitCmd(a))
	return cmd
}

// features loads the main checkout's features, warning about any that failed to load.
func (a *app) features(ctx context.Context) (*feature.Store, error) {
	root, err := a.root(ctx)
	if err != nil {
		return nil, err
	}
	store, err := feature.Load(root)
	if err != nil {
		return nil, err
	}
	for _, p := range store.Problems {
		fmt.Fprintln(a.stderr, "warning:", p.Error())
	}
	return store, nil
}

// featureJSON is the stable machine-readable form of a feature.
type featureJSON struct {
	ID        string        `json:"id"`
	Slug      string        `json:"slug"`
	Title     string        `json:"title"`
	Status    ticket.Status `json:"status"`
	Derived   bool          `json:"derived"`
	Kind      string        `json:"kind"`
	BlockedBy []string      `json:"blocked_by"`
	Attempts  int           `json:"attempts"`
	Worker    string        `json:"worker"`
	Branch    string        `json:"branch"`
	Worktree  string        `json:"worktree"`
	PR        string        `json:"pr"`
	Path      string        `json:"path"`
	Tickets   []ticketJSON  `json:"tickets"`
}

func featureToJSON(f *feature.Feature) featureJSON {
	tickets := make([]ticketJSON, len(f.Tickets))
	for i, t := range f.Tickets {
		tickets[i] = toJSON(t)
	}
	return featureJSON{
		ID: f.ID(), Slug: f.Slug, Title: f.Title(), Status: f.Status, Derived: f.Derived, Kind: f.Kind,
		BlockedBy: blockers(f), Attempts: f.Attempts, Worker: f.Worker, Branch: f.Branch,
		Worktree: f.Worktree, PR: f.PR, Path: f.Path, Tickets: tickets,
	}
}

func blockers(f *feature.Feature) []string {
	out := make([]string, len(f.BlockedBy))
	for i, n := range f.BlockedBy {
		out[i] = feature.FormatSerial(n)
	}
	return out
}

func (a *app) printJSON(v any) error {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newFeatureLsCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List features",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := a.features(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				out := make([]featureJSON, len(store.Features))
				for i, f := range store.Features {
					out[i] = featureToJSON(f)
				}
				return a.printJSON(out)
			}
			if len(store.Features) == 0 {
				fmt.Fprintln(a.stderr, "no features under", store.Root+"/"+ticket.ScratchDir)
				return nil
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATUS\tTICKETS\tSLUG\tBLOCKED BY")
			for _, f := range store.Features {
				fmt.Fprintf(w, "%s\t%s\t%d/%d done\t%s\t%s\n", f.ID(), statusText(f),
					f.DoneTickets(), len(f.Tickets), f.Slug, strings.Join(blockers(f), ","))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// statusText marks a status derived from the tickets with a trailing "*" and the inbox as such.
func statusText(f *feature.Feature) string {
	s := string(f.Status)
	if f.Derived {
		s += "*"
	}
	if f.Kind != "" {
		s += " (" + f.Kind + ")"
	}
	return s
}

func newFeatureShowCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <NNNNN>",
		Short: "Print one feature and its tickets",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := feature.ParseSerial(args[0])
			if err != nil {
				return err
			}
			store, err := a.features(cmd.Context())
			if err != nil {
				return err
			}
			f := store.Get(serial)
			if f == nil {
				return fmt.Errorf("no feature %s", feature.FormatSerial(serial))
			}
			if asJSON {
				return a.printJSON(featureToJSON(f))
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintf(w, "feature:\t%s %s\n", f.ID(), f.Slug)
			fmt.Fprintf(w, "title:\t%s\n", f.Title())
			fmt.Fprintf(w, "status:\t%s\n", statusText(f))
			fmt.Fprintf(w, "spec:\t%s\n", f.Path)
			for _, kv := range [][2]string{
				{"blocked by", strings.Join(blockers(f), ",")},
				{"worker", f.Worker}, {"branch", f.Branch}, {"worktree", f.Worktree}, {"pr", f.PR},
			} {
				if kv[1] != "" {
					fmt.Fprintf(w, "%s:\t%s\n", kv[0], kv[1])
				}
			}
			if f.Attempts > 0 {
				fmt.Fprintf(w, "attempts:\t%d\n", f.Attempts)
			}
			fmt.Fprintf(w, "tickets:\t%d/%d done\n", f.DoneTickets(), len(f.Tickets))
			if err := w.Flush(); err != nil {
				return err
			}
			if len(f.Tickets) == 0 {
				return nil
			}
			fmt.Fprintln(a.stdout)
			w = tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATUS\tTITLE")
			for _, t := range f.Tickets {
				fmt.Fprintf(w, "%s\t%s\t%s\n", t.ID, t.Status, t.Title)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newFeatureReadyCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ready <NNNNN>",
		Short: "Mark a draft or failed feature, and every draft ticket in it, ready for dispatch",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := feature.ParseSerial(args[0])
			if err != nil {
				return err
			}
			actor, _, err := caller()
			if err != nil {
				return err
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			res, err := action.ReadyFeature(root, actor, serial)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res)
			return nil
		},
	}
}

func newFeatureFailCmd(a *app) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "fail <NNNNN>",
		Short: "Mark a feature failed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := feature.ParseSerial(args[0])
			if err != nil {
				return err
			}
			actor, _, err := caller()
			if err != nil {
				return err
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			_, ev, err := feature.Transition(root, feature.Request{
				Serial: serial, To: ticket.Failed, Actor: actor, Detail: reason,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why the feature failed (recorded in the event log)")
	return cmd
}

func newFeatureSubmitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "submit [<NNNNN>]",
		Short: "Feature worker only: submit the feature for grading once every ticket is done",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := featureScope()
			if err != nil {
				return err
			}
			if serial == 0 {
				return fmt.Errorf("worker-only command: $%s is not set", envFeature)
			}
			if len(args) > 0 {
				n, err := feature.ParseSerial(args[0])
				if err != nil {
					return err
				}
				if n != serial {
					return fmt.Errorf("worker for feature %s may not act on feature %s",
						feature.FormatSerial(serial), feature.FormatSerial(n))
				}
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			ev, err := feature.Submit(root, serial)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
}
