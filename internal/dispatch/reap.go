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
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Active reports whether a job in status s has a worker that is (or should be) working on it.
func Active(s ticket.Status) bool {
	return slices.Contains([]ticket.Status{ticket.InProgress, ticket.NeedsInput, ticket.Grading, ticket.Review, ticket.Merging}, s)
}

// ReapResult lists what Reap removed. Tabs are the tabs it asked the app to close.
type ReapResult struct {
	Terminals []string
	Tabs      []string
	Worktree  string // "" if there was none
	// Reviews are the job's review worktrees it removed (ReviewWorktree).
	Reviews []string
	Branch  string // "" if there was none
	// Digest is a note for the reap's event detail when writing the job's cost digest failed,
	// else "". A failed digest doesn't stop the reap.
	Digest string
	// Teardown is a note for the reap's event detail when the project's teardown commands
	// failed (`teardown failed: "<command>": <error>`), else "", also when there were none. A
	// failed teardown doesn't stop the reap or keep the worktree.
	Teardown string
	// Root is the main checkout of the job's repo, where it was reaped.
	Root string
}

// Reap removes job serial's terminals (its worker, graders, reviewers and judge), their tabs, its
// worktree, its review worktrees and its local branch. It refuses an active job unless force is set. Anything already
// gone is skipped, so Reap is safe to repeat. It doesn't change the job's status. Before removing
// anything it writes the job's cost digest (writeDigest). Once the terminals are closed it runs
// the project's teardown commands in the worktree, when it exists, before removing it.
func (d *Dispatcher) Reap(ctx context.Context, serial int, force bool) (ReapResult, error) {
	data := d.data()
	f, err := job.Find(data, serial)
	if err != nil {
		return ReapResult{}, err
	}
	if d, err = d.ForJob(f); err != nil {
		return ReapResult{}, err
	}
	root := d.root()
	plan := JobPlanFor(d.Config, f)
	id := plan.ID
	worker, worktree, branch := f.Worker, or(f.Worktree, plan.Worktree), or(f.Branch, plan.Branch)
	if Active(f.Status) && !force {
		return ReapResult{}, fmt.Errorf("job %s is %s: reaping would stop its worker (use --force)", f.ID(), f.Status)
	}

	res := ReapResult{Root: root}
	res.Digest = writeDigest(data, f)

	rec, err := LoadRecord(data, id)
	if err != nil {
		return res, err
	}
	terms, err := hc.ListJob(ctx, d.Core, hc.ListParams{All: true, Labels: map[string]string{hc.LabelProject: d.Config.Project}}, f.ID())
	if err != nil {
		return res, err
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
		// A shaping session is a person's: they close it, never reap.
		if !term.Shapes() {
			add(term.Address, term.Label(app.LabelTab))
		}
	}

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
	if err := removeRecord(data, id); err != nil {
		return res, err
	}
	if err := os.Remove(SettingsPath(data, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, err
	}

	paths, err := d.Git.Worktrees(ctx, root)
	if err != nil {
		return res, err
	}
	if HasWorktree(paths, worktree) {
		res.Worktree = worktree
		if len(d.Config.Teardown) > 0 {
			hp := plan
			hp.Worktree, hp.Branch = worktree, branch
			res.Teardown = teardownNote(d.teardown(ctx, hp))
		}
	}
	if err := d.Git.RemoveWorktree(ctx, root, worktree); err != nil {
		return res, err
	}
	for _, p := range ReviewWorktrees(d.Config, serial, paths) {
		note, err := d.RemoveReviewWorktree(ctx, f, p)
		if err != nil {
			return res, err
		}
		res.Reviews = append(res.Reviews, p)
		if note != "" && res.Teardown == "" {
			res.Teardown = note
		}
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

// teardownNote is err, a failed teardown, as a one-line note for the reap's detail: the command
// and its error without the output's tail. It is "" when err is nil.
func teardownNote(err error) string {
	if err == nil {
		return ""
	}
	if he, ok := errors.AsType[*hook.Error](err); ok {
		return fmt.Sprintf("teardown failed: %q: %v", he.Command, he.Err)
	}
	return err.Error()
}

// HasWorktree reports whether worktree is one of paths, the worktrees git lists. Git lists them
// by their symlink-resolved paths, so worktree is resolved before the comparison: a worktree
// reached through a symlink (macOS's /tmp is /private/tmp) still matches.
func HasWorktree(paths []string, worktree string) bool {
	if worktree == "" {
		return false
	}
	clean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	want := clean(worktree)
	return slices.ContainsFunc(paths, func(p string) bool { return p == worktree || clean(p) == want })
}

// terminalExists reports whether the core still has the terminal at addr.
func terminalExists(ctx context.Context, core hc.API, addr string) (bool, error) {
	_, err := core.Get(ctx, addr)
	if hc.IsKind(err, hc.KindNotFound) {
		return false, nil
	}
	return err == nil, err
}

// writeDigest writes job f's cost digest, state/costs/<NNNNN>.json (cost.Write, only when its
// content changed), from the worker and grader sessions the event log records for it. A job
// whose log records no session gets none. It returns a note for the reap's detail when it
// failed, else "".
func writeDigest(data string, f *job.Job) string {
	evs, err := events.Read(data)
	if err == nil {
		refs := cost.Refs(evs, f.Serial)
		if len(refs) == 0 {
			return ""
		}
		d := cost.Build(cost.Job{Serial: f.Serial, Slug: f.Slug, Kind: f.Playbook().Kind, Tickets: len(f.Tickets)}, refs, cost.Find)
		_, err = cost.Write(data, d)
	}
	if err != nil {
		return "cost digest failed: " + err.Error()
	}
	return ""
}
