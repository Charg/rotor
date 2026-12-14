package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/job"
)

func newStatsCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "stats [<NNNNN>...]",
		Short: "Sum the cost digests reap writes, per job and per kind",
		Long: "Print one row per job with a cost digest (state/costs/<NNNNN>.json in the project's data directory, written at reap):\n" +
			"dollars by role and tokens by type, then a total and a per-kind summary. With serials,\n" +
			"only those jobs; a job without a digest is skipped and listed.",
		RunE: func(cmd *cobra.Command, args []string) error {
			var serials []int
			for _, arg := range args {
				n, err := job.ParseSerial(arg)
				if err != nil {
					return err
				}
				serials = append(serials, n)
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			if len(serials) == 0 {
				if serials, err = cost.Serials(data); err != nil {
					return err
				}
			}
			var ds []cost.Digest
			var skipped []int
			for _, n := range serials {
				d, err := cost.Load(data, n)
				if errors.Is(err, os.ErrNotExist) {
					skipped = append(skipped, n)
					continue
				}
				if err != nil {
					return err
				}
				ds = append(ds, d)
			}
			s := cost.Sum(ds, skipped)
			if asJSON {
				enc := json.NewEncoder(a.stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(s)
			}
			return printStats(a.stdout, s)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the figures as JSON")
	return cmd
}

func printStats(out io.Writer, s cost.Stats) error {
	if len(s.Jobs) == 0 {
		fmt.Fprintln(out, "no cost digests")
	} else {
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "JOB\tSLUG\tKIND\tTICKETS\tWORKER\tGRADER\tREVIEW\tTOTAL\tINPUT\tCACHE READ\tWRITE 5M\tWRITE 1H\tOUTPUT\t")
		row := func(r cost.Row, id string) {
			t := r.Tokens
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", id, r.Slug, r.Kind, r.Tickets,
				usd(r.Worker), usd(r.Grader), usd(r.Review), usd(r.Total),
				tokens(t.Input), tokens(t.CacheRead), tokens(t.CacheWrite5m), tokens(t.CacheWrite1h), tokens(t.Output))
		}
		for _, r := range s.Jobs {
			row(r, job.FormatSerial(r.Serial))
		}
		row(s.Total, "total")
		if err := w.Flush(); err != nil {
			return err
		}

		fmt.Fprintln(out)
		w = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "KIND\tJOBS\tDOLLARS\tPER JOB\t")
		for _, k := range s.Kinds {
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t\n", k.Kind, k.Jobs, usd(k.Dollars), usd(k.PerJob))
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	if len(s.Skipped) > 0 {
		ids := make([]string, len(s.Skipped))
		for i, n := range s.Skipped {
			ids[i] = job.FormatSerial(n)
		}
		fmt.Fprintf(out, "\nno cost digest: %s\n", strings.Join(ids, ", "))
	}
	return nil
}

func usd(d float64) string { return fmt.Sprintf("$%.2f", d) }

// tokens is n in thousands (k) or millions (M) of tokens.
func tokens(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
}
