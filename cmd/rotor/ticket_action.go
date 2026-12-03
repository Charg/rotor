package main

import (
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// runAttach runs `hc attach` on this terminal (a seam for tests).
var runAttach = func(cmd *exec.Cmd) error {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func newTicketLogCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "log <id>",
		Short: "Print a ticket's event log",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			if _, err := ticket.Find(root, id); err != nil {
				return err
			}
			evs, err := events.Read(root)
			if err != nil {
				return err
			}
			for _, e := range action.Log(evs, id) {
				fmt.Fprintln(a.stdout, e.TS.Local().Format(time.DateTime)+"  "+action.FormatEvent(e))
			}
			return nil
		},
	}
}

func newFeatureLogCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "log <NNNNN>",
		Short: "Print a feature's event log, its tickets' included",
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
			if _, err := feature.Find(root, serial); err != nil {
				return err
			}
			evs, err := events.Read(root)
			if err != nil {
				return err
			}
			for _, e := range action.Log(evs, ticket.FeatureID(serial)) {
				fmt.Fprintln(a.stdout, e.TS.Local().Format(time.DateTime)+"  "+e.Ticket+"  "+action.FormatEvent(e))
			}
			return nil
		},
	}
}

func newFeatureFocusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "focus <NNNNN>",
		Short: "Show a feature's worker in the herdr app, or attach to it here when there is no app",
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
			f, err := feature.Find(root, serial)
			if err != nil {
				return err
			}
			headless, err := action.Focus(cmd.Context(), newApp(), f.Worker)
			if err != nil || !headless {
				return err
			}
			// hc starts a core when there is none: only attach to one that's running.
			if _, err := newCore(cmd.Context()); err != nil {
				return err
			}
			return runAttach(action.AttachCommand(f.Worker))
		},
	}
}
