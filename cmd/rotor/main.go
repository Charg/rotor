// Command rotor is a ticket board and dispatcher for coding agents running in herdr.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/ticket"
	"github.com/Charg/rotor/internal/tui"
)

func main() {
	if err := newRootCmd(os.Stdout, os.Stderr).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "rotor:", err)
		os.Exit(1)
	}
}

// app is the state every command shares. Fields are resolved lazily so commands that don't need a
// repository (help, completion) work anywhere.
type app struct {
	dir    string
	stdout io.Writer
	stderr io.Writer
	git    gitx.Git
}

// root returns the main checkout of the repository containing --dir.
func (a *app) root(ctx context.Context) (string, error) {
	return a.git.MainRoot(ctx, a.dir)
}

// project loads the main checkout's config and tickets.
func (a *app) project(ctx context.Context) (config.Config, *ticket.Store, error) {
	root, err := a.root(ctx)
	if err != nil {
		return config.Config{}, nil, err
	}
	cfg, err := config.Load(root)
	if err != nil {
		return config.Config{}, nil, err
	}
	store, err := ticket.Load(root)
	if err != nil {
		return config.Config{}, nil, err
	}
	for _, p := range store.Problems {
		fmt.Fprintln(a.stderr, "warning:", p.Error())
	}
	return cfg, store, nil
}

func newRootCmd(stdout, stderr io.Writer) *cobra.Command {
	a := &app{stdout: stdout, stderr: stderr}
	cmd := &cobra.Command{
		Use:           "rotor",
		Short:         "Ticket board and dispatcher for coding agents running in herdr",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		Version:       Version(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := a.root(cmd.Context())
			if err != nil {
				return err
			}
			cfg, err := config.Load(root)
			if err != nil {
				return err
			}
			return tui.Board(cmd.Context(), cfg, Version())
		},
	}
	cmd.SetVersionTemplate("rotor {{.Version}}\n")
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.PersistentFlags().StringVarP(&a.dir, "dir", "C", ".", "run as if started in this directory")
	cmd.AddCommand(newTicketCmd(a), newJobCmd(a), newFeatureAliasCmd(a), newConcernCmd(a), newDebugCmd(a))
	cmd.AddCommand(newInitCmd(a), newDoctorCmd(a), newStatsCmd(a))
	cmd.AddCommand(newDispatchCmd(a), newReapCmd(a), newGradeCmd(a), newPauseCmd(a), newResumeCmd(a))
	return cmd
}
