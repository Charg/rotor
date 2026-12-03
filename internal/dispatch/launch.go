package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/hc"
)

// launch is what a ticket's and a feature's worker start share, from the worktree to the first
// prompt. res.Plan says where the worker lives.
type launch struct {
	// reuse carries on in an existing worktree (a redispatch); otherwise one must not exist yet.
	reuse    bool
	settings Settings
	prompt   string
	env      map[string]string
	// beforeSend, if set, runs once the worker is up, right before the prompt goes out.
	beforeSend func(addr string) error
}

// launch cuts (or reuses) the worktree, writes the worker's settings, opens its terminal in a tab,
// records it, waits for it to boot and sends the prompt. It fills in res, names the step it is on
// in *step, and pushes onto u what undoes each step done.
func (d *Dispatcher) launch(ctx context.Context, l launch, res *Result, u *undo, step *string) error {
	root, plan := d.root(), res.Plan

	*step = "worktree"
	_, err := os.Stat(plan.Worktree)
	switch {
	case err == nil && l.reuse:
		// The dead worker's worktree, with whatever it left uncommitted: carry on in it.
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s already exists (reap %s first)", plan.Worktree, plan.ID)
	default:
		if err := os.MkdirAll(filepath.Dir(plan.Worktree), 0o755); err != nil {
			return err
		}
		created, err := d.Git.AddWorktree(ctx, root, plan.Worktree, plan.Branch, or(d.Base, "HEAD"))
		if err != nil {
			return err
		}
		if created {
			u.push(func(ctx context.Context) error { return d.Git.DeleteBranch(ctx, root, plan.Branch) })
		}
		u.push(func(ctx context.Context) error { return d.Git.RemoveWorktree(ctx, root, plan.Worktree) })
	}

	*step = "settings"
	settings, err := writeSettings(plan.Worktree, l.settings)
	if err != nil {
		return err
	}

	*step = "space"
	space, err := d.space(ctx, res)
	if err != nil {
		return err
	}

	*step = "run"
	labels := d.labels(plan.ID)
	labels[hc.LabelRole] = hc.RoleWorker
	term, tab, err := app.OpenTerminalTab(ctx, d.App, d.Core, space, plan.Tab, hc.RunParams{
		Argv:   append(slices.Clone(d.Config.Worker.Command), "--settings", settings),
		Cwd:    plan.Worktree,
		Env:    l.env,
		Labels: labels,
		Name:   plan.Name,
	}, app.ShowTimeout(d.ShowTimeout), app.ShowPoll(d.Poll))
	if err != nil {
		return err
	}
	res.Terminal = term.Address
	if tab.ID != "" {
		res.Space, res.TabID = space, tab.ID
	} else if res.Headless == "" {
		res.Headless = "app unavailable"
	}
	tabID := res.TabID
	u.push(func(ctx context.Context) error {
		return app.CloseTerminalTab(ctx, d.App, d.Core, term.Address, tabID)
	})

	*step = "record"
	if err := saveRecord(root, plan.ID, Record{Terminal: term.Address, Space: res.Space, Tab: res.TabID}); err != nil {
		return err
	}
	u.push(func(context.Context) error { return removeRecord(root, plan.ID) })

	*step = "boot"
	if err := d.boot(ctx, term.Address); err != nil {
		return err
	}

	*step = "send"
	if l.beforeSend != nil {
		if err := l.beforeSend(term.Address); err != nil {
			return err
		}
	}
	sent, err := hc.SendWhenReady(ctx, d.Core, hc.SendParams{Terminal: term.Address, Text: l.prompt})
	if err != nil {
		return err
	}
	if sent.Outcome != hc.SendDelivered {
		return fmt.Errorf("worker %s is %s", term.Address, sent)
	}
	return nil
}
