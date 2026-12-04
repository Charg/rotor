package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/feature"
)

func newFeatureReportCmd(a *app) *cobra.Command {
	var open bool
	cmd := &cobra.Command{
		Use:   "report <NNNNN>",
		Short: "Print a done spike's report path, or open it in $EDITOR with --open",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := feature.ParseSerial(args[0])
			if err != nil {
				return err
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			path, err := action.Report(root, serial)
			if err != nil {
				return err
			}
			if !open {
				fmt.Fprintln(a.stdout, path)
				return nil
			}
			c := action.EditorCommand(path)
			c.Stdin, c.Stdout, c.Stderr = cmd.InOrStdin(), a.stdout, a.stderr
			if err := c.Run(); err != nil {
				return fmt.Errorf("open report %s: %w", path, err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&open, "open", false, "open the report in $EDITOR (else vi) instead of printing its path")
	return cmd
}
