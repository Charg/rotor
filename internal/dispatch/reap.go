package dispatch

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Active reports whether a feature in status s has a worker that is (or should be) working on it.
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

// Reap removes feature serial's terminals (its worker and its tickets' graders), their tabs, its
// worktree and its local branch. It refuses an active feature unless force is set. Anything already
// gone is skipped, so Reap is safe to repeat. It doesn't change the feature's status.
func (d *Dispatcher) Reap(ctx context.Context, serial int, force bool) (ReapResult, error) {
	root := d.root()
	f, err := feature.Find(root, serial)
	if err != nil {
		return ReapResult{}, err
	}
	plan := FeaturePlanFor(d.Config, f)
	id := plan.ID
	worker, worktree, branch := f.Worker, or(f.Worktree, plan.Worktree), or(f.Branch, plan.Branch)
	labels := map[string]string{hc.LabelProject: d.Config.Project, hc.LabelFeature: f.ID()}
	if Active(f.Status) && !force {
		return ReapResult{}, fmt.Errorf("feature %s is %s: reaping would stop its worker (use --force)", f.ID(), f.Status)
	}

	rec, err := LoadRecord(root, id)
	if err != nil {
		return ReapResult{}, err
	}
	terms, err := d.Core.List(ctx, hc.ListParams{All: true, Labels: labels})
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
	add(worker, "")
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
		if err := app.CloseTerminalTab(ctx, d.App, d.Core, addr, tabOf[addr]); err != nil {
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
