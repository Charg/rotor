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

// ReapResult lists what Reap removed. Tabs are the tabs it asked the app to close.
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

	rec, err := LoadRecord(root, id)
	if err != nil {
		return ReapResult{}, err
	}
	terms, err := d.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: d.Config.Project, hc.LabelTicket: id.String(),
	}})
	if err != nil {
		return ReapResult{}, err
	}
	// Each terminal with the tab it runs in: from the record, else its herdr.tab label.
	tabOf := map[string]string{}
	var addrs []string
	add := func(addr, tab string) {
		if addr == "" {
			return
		}
		if _, ok := tabOf[addr]; !ok {
			addrs = append(addrs, addr)
		}
		if tab != "" || tabOf[addr] == "" {
			tabOf[addr] = tab
		}
	}
	add(rec.Terminal, rec.Tab)
	add(t.Worker, "")
	for _, term := range terms {
		add(term.Address, term.Label(app.LabelTab))
	}

	var res ReapResult
	var errs []error
	for _, addr := range addrs {
		existed, err := terminalExists(ctx, d.Core, addr)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := closeTerminalTab(ctx, d.App, d.Core, addr, tabOf[addr]); err != nil {
			errs = append(errs, err)
			continue
		}
		if existed {
			res.Terminals = append(res.Terminals, addr)
		}
		if tab := tabOf[addr]; tab != "" && !slices.Contains(res.Tabs, tab) {
			res.Tabs = append(res.Tabs, tab)
		}
	}
	if err := errors.Join(errs...); err != nil {
		// Keep the worktree while something may still be running in it.
		return res, err
	}
	if err := removeRecord(root, id); err != nil {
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

// terminalExists reports whether the core still has the terminal at addr.
func terminalExists(ctx context.Context, core hc.API, addr string) (bool, error) {
	_, err := core.Get(ctx, addr)
	if hc.IsKind(err, hc.KindNotFound) {
		return false, nil
	}
	return err == nil, err
}

// removeTerminal kills and forgets a terminal. One that is already gone is not an error.
func removeTerminal(ctx context.Context, core hc.API, addr string) error {
	if _, err := core.Kill(ctx, addr); hc.IsKind(err, hc.KindNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	// The program may take a moment to exit after the kill.
	for range 50 {
		err := core.Remove(ctx, addr)
		switch {
		case err == nil, hc.IsKind(err, hc.KindNotFound):
			return nil
		case !hc.IsKind(err, hc.KindLive):
			return err
		}
		if err := sleep(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
	return fmt.Errorf("terminal %s is still live after being killed", addr)
}
