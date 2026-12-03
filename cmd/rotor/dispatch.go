package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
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

// dispatcher builds a Dispatcher for the main checkout.
func (a *app) dispatcher(ctx context.Context) (*dispatch.Dispatcher, error) {
	root, err := a.root(ctx)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(root)
	if err != nil {
		return nil, err
	}
	core, err := newCore(ctx)
	if err != nil {
		return nil, err
	}
	return &dispatch.Dispatcher{Config: cfg, Core: core, App: newApp(), Git: a.git, GH: doctor.GHCLI{}}, nil
}

func newDispatchCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "dispatch <id>",
		Short: "Start a worker on a ready ticket: worktree, terminal in a new tab, first prompt",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := idArg(args)
			if err != nil {
				return err
			}
			d, err := a.dispatcher(cmd.Context())
			if err != nil {
				return err
			}
			res, err := d.Dispatch(cmd.Context(), id)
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
