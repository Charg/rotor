package main

import (
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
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
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			if _, err := ticket.Find(data, id); err != nil {
				return err
			}
			evs, err := events.Read(data)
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

func newJobLogCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "log <NNNNN>",
		Short: "Print a job's event log, its tickets' included",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			if _, err := job.Find(data, serial); err != nil {
				return err
			}
			evs, err := events.Read(data)
			if err != nil {
				return err
			}
			for _, e := range action.Log(evs, ticket.JobID(serial)) {
				fmt.Fprintln(a.stdout, e.TS.Local().Format(time.DateTime)+"  "+e.Ticket+"  "+action.FormatEvent(e))
			}
			return nil
		},
	}
}

func newJobFocusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "focus <NNNNN>",
		Short: "Show a job's worker in the herdr app, or attach to it here when there is no app",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			f, err := job.Find(data, serial)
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

func newJobShapeCmd(a *app) *cobra.Command {
	var focus string
	cmd := &cobra.Command{
		Use:   "shape <NNNNN> [--proposal P<n>]",
		Short: "Open a draft job's own shaping session, or a done spike's to triage its proposals (the planner's agent), or focus it",
		Long: "Open a draft job's shaping session: the planner's agent in a tab of its own (s-<NNNNN>) in the\n" +
			"job's repo's main checkout, told by its session start which job it shapes and to use the\n" +
			"rotor-planner skill. A live one is focused; otherwise its recorded session is resumed with the\n" +
			"planner's resume command when the transcript still exists, else the planner's command starts\n" +
			"fresh. With no app, it prints how to attach.\n\n" +
			"A done spike with open proposals gets the same session to triage them with the human (rotor\n" +
			"proposal): --proposal P<n> names an open one for it to start with. Only a draft job, or such a\n" +
			"spike, is shaped.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			n := 0
			if focus != "" {
				if n, err = proposal.ParseRef(focus); err != nil {
					return fmt.Errorf("--proposal: %w", err)
				}
			}
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			f, err := job.Find(cfg.Data, serial)
			if err != nil {
				return err
			}
			if err := action.Shapeable(f); err != nil {
				return err
			}
			if n != 0 {
				if !action.Triage(f) {
					return fmt.Errorf("--proposal: job %s is %s, not a done spike in triage", f.ID(), f.Status)
				}
				if proposal.Find(action.OpenProposals(f), n) == nil {
					return fmt.Errorf("--proposal: spike %s has no open proposal %s", f.ID(), proposal.Ref(n))
				}
			}
			repo, err := cfg.ForRepo(f.Repo)
			if err != nil {
				return err
			}
			core, err := newCore(cmd.Context())
			if err != nil {
				return err
			}
			res, err := action.ShapeJob(cmd.Context(), action.Shape{
				Config: repo, App: newApp(), Core: core, Data: cfg.Data, Transcript: cost.Find, Proposal: n,
			}, serial)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&focus, "proposal", "", "a done spike's open proposal (P<n>) for its triage session to start with")
	return cmd
}
