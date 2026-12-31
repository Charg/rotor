package main

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ship/preview"
)

func newPreviewCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "preview <job>",
		Short: "Rebuild a merging job's preview now ([preview] in rotor.toml)",
		Long: "Ask the board's reconciler to build the merging job's preview at its branch head again, even\n" +
			"a head built or failed before. The build runs in a previewer terminal on the next pass.\n" +
			"Previews also build on their own when a job enters merging or its head moves.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, serial, err := a.previewRequest(cmd, args[0])
			if err != nil {
				return err
			}
			if err := preview.RequestBuild(cfg, serial, time.Now()); err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "job %s: preview rebuild queued\n", job.FormatSerial(serial))
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "deliver <job>",
		Short: "Deliver a merging job's current preview build again",
		Long: "Queue the delivery of the job's current preview build with [preview] deliver, replacing any\n" +
			"pending delivery and its retries. The reconciler runs it on its next pass.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, serial, err := a.previewRequest(cmd, args[0])
			if err != nil {
				return err
			}
			sha, err := preview.Redeliver(cfg, serial)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "job %s: delivery of the preview of %s queued\n", job.FormatSerial(serial), preview.Short(sha))
			return nil
		},
	})
	return cmd
}

// previewRequest checks a preview command is a person's (action.PersonOnly, as rotor ship is)
// and returns the project's config and the job's serial.
func (a *app) previewRequest(cmd *cobra.Command, arg string) (_ config.Config, serial int, err error) {
	if err := action.PersonOnly(os.Getenv, "ask for a preview build or delivery"); err != nil {
		return config.Config{}, 0, err
	}
	if serial, err = job.ParseSerial(arg); err != nil {
		return config.Config{}, 0, err
	}
	cfg, err := a.open(cmd.Context())
	return cfg, serial, err
}
