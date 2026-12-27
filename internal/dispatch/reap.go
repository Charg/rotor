package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/slot"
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
	// Backup is what Branch was renamed to (BackupBranch) rather than deleted, because it had
	// commits of its own; "" when it was deleted or there was none.
	Backup string
	// Digest is a note for the reap's event detail when writing the job's cost digest failed,
	// else "". A failed digest doesn't stop the reap.
	Digest string
	// Teardown is a note for the reap's event detail when the project's teardown commands
	// failed (`teardown failed: "<command>": <error>`), else "", also when there were none. A
	// failed teardown doesn't stop the reap or keep the worktree. A failed [preview] teardown
	// (preview.Finish) is joined to it with "; ".
	Teardown string
	// Root is the main checkout of the job's repo, where it was reaped.
	Root string
}

// ReapOptions say what a reap may destroy.
type ReapOptions struct {
	// Active reaps an active job, stopping its worker.
	Active bool
	// DropBranch deletes a branch with commits of its own rather than backing it up.
	DropBranch bool
}

// BackupPrefix starts the name a reap backs a job's branch up to (BackupBranch).
const BackupPrefix = "rotor/backup/"

// BackupBranch is where a reap backs job serial's branch up: rotor/backup/<NNNNN>, or
// rotor/backup/<NNNNN>-<sha7> when taken is true (an earlier backup of the job has the name).
func BackupBranch(serial int, sha string, taken bool) string {
	name := BackupPrefix + job.FormatSerial(serial)
	if taken {
		name += "-" + sha[:min(7, len(sha))]
	}
	return name
}

// Reap removes job serial's terminals, tabs, worktree and branch as ReapWith does: force reaps an
// active job (rotor reap --force). A branch with commits of its own is backed up, never deleted.
func (d *Dispatcher) Reap(ctx context.Context, serial int, force bool) (ReapResult, error) {
	return d.ReapWith(ctx, serial, ReapOptions{Active: force})
}

// ReapWith removes job serial's terminals (its worker, graders, reviewers and judge), their tabs, its
// worktree, its review worktrees and its local branch. It refuses an active job unless opts.Active. A
// branch with commits of its own (gitx.Git.Unmerged) of a job that isn't done is renamed to
// BackupBranch instead of deleted, unless opts.DropBranch; a done job's work has merged. Anything already
// gone is skipped, so ReapWith is safe to repeat. It doesn't change the job's status. Before removing
// anything it writes the job's cost digest (writeDigest). Once the terminals are closed it runs
// the project's teardown commands in the worktree, when it exists, before removing it. The job's
// previewer terminals (hc.LabelPreview) close with the rest, and its [preview] ends first
// (preview.Finish: teardown once if a build ever ran, then its artifacts and record go), so a done
// or failed job's preview is torn down on any reap; a failed preview teardown is a note in
// Teardown and keeps nothing.
func (d *Dispatcher) ReapWith(ctx context.Context, serial int, opts ReapOptions) (ReapResult, error) {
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
	if Active(f.Status) && !opts.Active {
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
	// The job's previewers ([preview] builds and deliveries) go with it.
	previewers, err := d.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{hc.LabelProject: d.Config.Project, hc.LabelPreview: f.ID()}})
	if err != nil {
		return res, err
	}
	terms = append(terms, previewers...)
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
	has := HasWorktree(paths, worktree)
	// The job's preview ends first, while its worktree is still there to tear down in.
	pc := d.Config
	pc.Data = data
	pnote, err := preview.Finish(ctx, pc, preview.Target{ID: ticket.JobID(f.Serial), Branch: branch, Worktree: worktree, Slot: slot.Of(data, worktree)})
	if err != nil {
		return res, err
	}
	if has {
		res.Worktree = worktree
		if len(d.Config.Teardown) > 0 {
			hp := plan
			hp.Worktree, hp.Branch = worktree, branch
			res.Teardown = teardownNote(d.teardown(ctx, hp))
		}
	}
	res.Teardown = joinNotes(res.Teardown, pnote)
	if err := d.Git.RemoveWorktree(ctx, root, worktree); err != nil {
		return res, err
	}
	if err := d.releaseSlot(worktree); err != nil {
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
		if res.Backup, err = d.backup(ctx, f, branch, opts); err != nil {
			return res, err
		}
		if res.Backup == "" {
			if err := d.Git.DeleteBranch(ctx, root, branch); err != nil {
				return res, err
			}
		}
		res.Branch = branch
	}
	return res, nil
}

// backup renames job f's branch to BackupBranch when it has commits of its own, f isn't done and
// opts don't drop it, and returns the new name; "" when the branch is to be deleted.
func (d *Dispatcher) backup(ctx context.Context, f *job.Job, branch string, opts ReapOptions) (string, error) {
	if opts.DropBranch || f.Status == ticket.Done {
		return "", nil
	}
	root := d.root()
	n, err := d.Git.Unmerged(ctx, root, branch)
	if err != nil || n == 0 {
		return "", err
	}
	sha, err := d.Git.Rev(ctx, root, "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	name := BackupBranch(f.Serial, sha, false)
	if taken, err := d.Git.BranchExists(ctx, root, name); err != nil {
		return "", err
	} else if taken {
		name = BackupBranch(f.Serial, sha, true)
	}
	return name, d.Git.RenameBranch(ctx, root, branch, name)
}

// joinNotes joins the non-empty notes with "; ".
func joinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(s string) bool { return s == "" }), "; ")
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
		d := cost.Build(cost.Job{Serial: f.Serial, Slug: f.Slug, Kind: f.Playbook().Kind, Tickets: len(f.Tickets)}, refs, cost.NewIndex(cost.ConfigDir()).Find)
		_, err = cost.Write(data, d)
	}
	if err != nil {
		return "cost digest failed: " + err.Error()
	}
	return ""
}

// serialName is a job worktree's base name (JobPlanFor: <NNNNN>), and reviewName what follows
// <project>- in a review worktree's (ReviewWorktree: <NNNNN>-review[-<name>]).
var (
	serialName = regexp.MustCompile(`^\d{5,}$`)
	reviewName = regexp.MustCompile(`^(\d{5,})-review(-.+)?$`)
)

// NamedSerial reads the job serial from base, a worktree's base name, when it is named the way
// rotor names a job's worktree under cfg (<NNNNN>) or one of its review worktrees
// (<project>-<NNNNN>-review[-<name>]). review reports which. It doesn't say the worktree is
// under cfg.WorktreeDir: the caller checks.
func NamedSerial(cfg config.Config, base string) (serial int, review, ok bool) {
	digits := base
	if !serialName.MatchString(base) {
		rest, found := strings.CutPrefix(base, cfg.Project+"-")
		m := reviewName.FindStringSubmatch(rest)
		if !found || m == nil {
			return 0, false, false
		}
		digits, review = m[1], true
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n == 0 {
		return 0, false, false
	}
	return n, review, true
}

// RemoveOrphanWorktree removes the worktree at path of repo (its name, "" the primary), one rotor
// named for job serial (NamedSerial) whose job no longer exists. It runs the repo's teardown
// commands in it first (HookEnv: ROTOR_JOB the serial, ROTOR_BRANCH the branch checked out
// there, "" when detached); a failed teardown never keeps the worktree, it comes back as note
// (teardownNote), and err is only a failure to remove it. Once it is removed its slot goes free.
// A path git doesn't list is skipped. It never deletes a branch.
func (d *Dispatcher) RemoveOrphanWorktree(ctx context.Context, repo, path string, serial int) (note string, err error) {
	cfg, err := d.Config.ForRepo(repo)
	if err != nil {
		return "", err
	}
	c := *d
	c.Config = cfg
	root := c.root()
	paths, err := c.Git.Worktrees(ctx, root)
	if err != nil {
		return "", err
	}
	if !HasWorktree(paths, path) {
		return "", nil
	}
	if len(cfg.Teardown) > 0 {
		branch, err := c.Git.CurrentBranch(ctx, path)
		if err != nil && !errors.Is(err, gitx.ErrDetached) {
			return "", err
		}
		note = teardownNote(c.teardown(ctx, Plan{ID: ticket.JobID(serial), Worktree: path, Branch: branch}))
	}
	if err := c.Git.RemoveWorktree(ctx, root, path); err != nil {
		return note, err
	}
	return note, c.releaseSlot(path)
}

// PruneWorktrees clears repo's (its name, "" the primary) git records of worktrees whose
// directory is gone (git worktree prune). Teardown can't run there: there is nothing to run it in.
func (d *Dispatcher) PruneWorktrees(ctx context.Context, repo string) error {
	cfg, err := d.Config.ForRepo(repo)
	if err != nil {
		return err
	}
	return d.Git.PruneWorktrees(ctx, cfg.Root)
}
