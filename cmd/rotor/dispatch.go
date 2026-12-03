package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/ticket"
)

// Seams for tests: the core and app dispatch and reap talk to.
var (
	newCore = func(ctx context.Context) (hc.API, error) {
		path, err := hc.SocketPath()
		if err != nil {
			return nil, err
		}
		c := hc.New(path)
		if _, err := c.CheckCompat(ctx); err != nil {
			return nil, err
		}
		return c, nil
	}
	newApp = func() herdrapp.App { return &herdrapp.CLI{} }
)

// featureArg parses a feature serial argument, <NNNNN>, as its ticket.FeatureID.
func featureArg(args []string) (ticket.ID, error) {
	serial, err := feature.ParseSerial(args[0])
	if err != nil {
		return ticket.ID{}, err
	}
	return ticket.FeatureID(serial), nil
}

// dispatcher builds a Dispatcher for the main checkout. It first takes the board lock, so a
// command can't race a running board's reconciler, and fails with lock.ErrHeld if another process
// has it. The caller holds the lock until it calls release.
func (a *app) dispatcher(ctx context.Context) (d *dispatch.Dispatcher, release func(), err error) {
	root, err := a.root(ctx)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := config.Load(root)
	if err != nil {
		return nil, nil, err
	}
	release, err = lock.Acquire(root)
	if err != nil {
		return nil, nil, err
	}
	core, err := newCore(ctx)
	if err != nil {
		release()
		return nil, nil, err
	}
	return &dispatch.Dispatcher{Config: cfg, Core: core, App: newApp(), Git: a.git, GH: doctor.GHCLI{}}, release, nil
}

func newDispatchCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "dispatch <NNNNN>",
		Short: "Start a worker on a ready feature: worktree, terminal in a new tab, first prompt",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := featureArg(args)
			if err != nil {
				return err
			}
			d, release, err := a.dispatcher(cmd.Context())
			if err != nil {
				return err
			}
			defer release()
			res, err := d.DispatchFeature(cmd.Context(), id.Feature)
			if err != nil {
				return fmt.Errorf("dispatch %s: %w", id, err)
			}
			fmt.Fprintf(a.stdout, "%s: ready → in-progress, worker %s (%s)\n", id, res.Terminal, res.Name)
			fmt.Fprintf(a.stdout, "  branch   %s\n  worktree %s\n", res.Branch, res.Worktree)
			if res.Headless != "" {
				fmt.Fprintf(a.stdout, "  headless: %s\n", res.Headless)
			} else {
				fmt.Fprintf(a.stdout, "  tab      %s (%s)\n", res.Tab, res.TabID)
			}
			return nil
		},
	}
}
