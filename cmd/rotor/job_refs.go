package main

import (
	"cmp"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
)

func newJobRefsCmd(a *app) *cobra.Command {
	var open bool
	cmd := &cobra.Command{
		Use:   "refs <NNNNN>",
		Short: "List a job's tracker refs and their URLs, or open them in the browser with --open",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			f, err := job.Find(cfg.Data, serial)
			if err != nil {
				return err
			}
			links := action.Refs(f, cfg.Tracker.URL)
			if len(links) == 0 {
				fmt.Fprintf(a.stdout, "job %s has no tracker refs\n", f.ID())
				return nil
			}
			if open {
				text, err := action.OpenRefs(cmd.Context(), cmp.Or[action.Opener](a.opener, action.BrowserOpener{}), f, cfg.Tracker.URL)
				if err != nil {
					return err
				}
				fmt.Fprintln(a.stdout, text)
				return nil
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			for _, l := range links {
				url := l.URL
				if url == "" {
					url = "(no [tracker] url)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", l.Field, l.Ref.Ref, url)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&open, "open", false, "open each ref in the browser instead of listing them")
	return cmd
}
