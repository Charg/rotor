package dispatch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Active reports whether a ticket in status s has a worker that is (or should be) working on it.
func Active(s ticket.Status) bool {
	return slices.Contains([]ticket.Status{ticket.InProgress, ticket.NeedsInput, ticket.Grading, ticket.Review}, s)
}

// ReapResult lists what Reap removed.
type ReapResult struct {
	Terminals []string
	Tabs      []string
	Worktree  string // "" if there was none
	Branch    string // "" if there was none
}

// Reap removes a ticket's terminals (worker and any grader), their tabs, its worktree and its local
// branch. It refuses an active ticket unless force is set. Anything already gone is skipped, so
// Reap is safe to repeat. It doesn't change the ticket's status.
func (d *Dispatcher) Reap(ctx context.Context, id ticket.ID, force bool) (ReapResult, error) {
	root := d.root()
	t, err := ticket.Find(root, id)
	if err != nil {
		return ReapResult{}, err
	}
	if Active(t.Status) && !force {
		return ReapResult{}, fmt.Errorf("ticket %s is %s: reaping would stop its worker (use --force)", id, t.Status)
	}
	plan := PlanFor(d.Config, t)
	worktree, branch := or(t.Worktree, plan.Worktree), or(t.Branch, plan.Branch)

	terms, err := d.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: d.Config.Project, hc.LabelTicket: id.String(),
	}})
	if err != nil {
		return ReapResult{}, err
	}
	addrs := make([]string, 0, len(terms)+1)
	var tabs []string
	for _, term := range terms {
		addrs = append(addrs, term.Address)
		if tab := term.Label(app.LabelTab); tab != "" && !slices.Contains(tabs, tab) {
			tabs = append(tabs, tab)
		}
	}
	if t.Worker != "" && !slices.Contains(addrs, t.Worker) {
		addrs = append(addrs, t.Worker)
	}

	var res ReapResult
	var errs []error
	// Close tabs first: the app ends the terminals in a tab it closes, and could otherwise close an
	// emptied tab itself between our calls.
	if d.App != nil && len(tabs) > 0 {
		layout, err := d.App.List(ctx)
		switch {
		case errors.Is(err, app.ErrUnavailable):
		case err != nil:
			errs = append(errs, err)
		default:
			for _, tab := range tabs {
				if _, _, ok := layout.Tab(tab); !ok {
					continue
				}
				if err := d.App.CloseTab(ctx, tab); err != nil && !errors.Is(err, app.ErrUnavailable) {
					errs = append(errs, err)
					continue
				}
				res.Tabs = append(res.Tabs, tab)
			}
		}
	}
	for _, addr := range addrs {
		gone, err := removeTerminalReport(ctx, d.Core, addr)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !gone {
			res.Terminals = append(res.Terminals, addr)
		}
	}
	if err := errors.Join(errs...); err != nil {
		// Keep the worktree while something may still be running in it.
		return res, err
	}

	paths, err := d.Git.Worktrees(ctx, root)
	if err != nil {
		return res, err
	}
	if slices.Contains(paths, worktree) {
		res.Worktree = worktree
	}
	if err := d.Git.RemoveWorktree(ctx, root, worktree); err != nil {
		return res, err
	}
	if ok, err := d.Git.BranchExists(ctx, root, branch); err != nil {
		return res, err
	} else if ok {
		if err := d.Git.DeleteBranch(ctx, root, branch); err != nil {
			return res, err
		}
		res.Branch = branch
	}
	return res, nil
}

// removeTerminal kills and forgets a terminal. One that is already gone is not an error.
func removeTerminal(ctx context.Context, core hc.API, addr string) error {
	_, err := removeTerminalReport(ctx, core, addr)
	return err
}

// removeTerminalReport is removeTerminal, also reporting whether the terminal was already gone.
func removeTerminalReport(ctx context.Context, core hc.API, addr string) (gone bool, err error) {
	if _, err := core.Kill(ctx, addr); hc.IsKind(err, hc.KindNotFound) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	// The program may take a moment to exit after the kill.
	for range 50 {
		err := core.Remove(ctx, addr)
		switch {
		case err == nil, hc.IsKind(err, hc.KindNotFound):
			return false, nil
		case !hc.IsKind(err, hc.KindLive):
			return false, err
		}
		if err := sleep(ctx, 100*time.Millisecond); err != nil {
			return false, err
		}
	}
	return false, fmt.Errorf("terminal %s is still live after being killed", addr)
}

// closeTab closes a tab if the app still shows it. No app is not an error.
func closeTab(ctx context.Context, a app.App, id string) error {
	layout, err := a.List(ctx)
	if errors.Is(err, app.ErrUnavailable) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, _, ok := layout.Tab(id); !ok {
		return nil
	}
	if err := a.CloseTab(ctx, id); err != nil && !errors.Is(err, app.ErrUnavailable) {
		return err
	}
	return nil
}
