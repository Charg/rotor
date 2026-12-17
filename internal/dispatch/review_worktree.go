package dispatch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/job"
)

// reviewPrefix is the base name every review worktree of job serial starts with:
// <project>-<NNNNN>-review.
func reviewPrefix(cfg config.Config, serial int) string {
	return fmt.Sprintf("%s-%s-review", cfg.Project, job.FormatSerial(serial))
}

// ReviewWorktree is where reviewer name (or the judge, review.Judge) of job serial reviews:
// <worktree_root>/<project>-<NNNNN>-review-<name>, or, with [review] isolate off, the one
// <worktree_root>/<project>-<NNNNN>-review every reviewer and the judge share.
func ReviewWorktree(cfg config.Config, serial int, name string) string {
	base := reviewPrefix(cfg, serial)
	if cfg.Review.Isolate {
		base += "-" + name
	}
	return filepath.Join(cfg.WorktreeDir(), base)
}

// LandingName is the name the landing worktree's path ends with (LandingWorktree): no reviewer may
// take it.
const LandingName = "landing"

// LandingWorktree is where an auto-accept verifies the commit it would push for job serial
// (merge.Verifier): <worktree_root>/<project>-<NNNNN>-review-landing, whether or not review
// worktrees are isolated. It is named as a review worktree, so ReviewWorktrees lists it and
// reap, a resume and leftovers treat it as one; create and remove it with AddReviewWorktree and
// RemoveReviewWorktree.
func LandingWorktree(cfg config.Config, serial int) string {
	return filepath.Join(cfg.WorktreeDir(), reviewPrefix(cfg, serial)+"-"+LandingName)
}

// ReviewWorktrees returns the review worktrees of job serial among paths, the worktrees git lists,
// each as ReviewWorktree spells it (under cfg.WorktreeDir, which may go through a symlink git
// resolves). It reads the file system to resolve symlinks: call it when observing, not planning.
func ReviewWorktrees(cfg config.Config, serial int, paths []string) []string {
	prefix := reviewPrefix(cfg, serial)
	var out []string
	for _, p := range paths {
		base := filepath.Base(p)
		if base != prefix && !strings.HasPrefix(base, prefix+"-") {
			continue
		}
		if p, ok := UnderWorktreeDir(cfg, p); ok {
			out = append(out, p)
		}
	}
	return out
}

// UnderWorktreeDir reports whether p, a path git lists (symlink-resolved), sits right under
// cfg.WorktreeDir, which may go through a symlink, and returns it spelled under WorktreeDir as
// configured; otherwise p itself and false. It reads the file system to resolve symlinks: call
// it when observing, not planning.
func UnderWorktreeDir(cfg config.Config, p string) (string, bool) {
	dir := cfg.WorktreeDir()
	if parent := filepath.Dir(filepath.Clean(p)); parent != dir && resolve(parent) != resolve(dir) {
		return p, false
	}
	return filepath.Join(dir, filepath.Base(p)), true
}

// resolve is p with its symlinks resolved, or p itself when that fails.
func resolve(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// reviewPlan is the Plan the setup and teardown commands of job f's review worktree at path see:
// ROTOR_WORKTREE is the review worktree, ROTOR_BRANCH the job's branch.
func (d *Dispatcher) reviewPlan(f *job.Job, path string) Plan {
	plan := JobPlanFor(d.Config, f)
	plan.Worktree, plan.Branch = path, or(f.Branch, plan.Branch)
	return plan
}

// AddReviewWorktree makes path a review worktree of job f detached at sha, and runs the project's
// setup commands in it (HookEnv). A worktree already at path is kept when it is checked out at
// sha (a shared review worktree, isolate off), else replaced. A new one claims a slot first when
// the project has [slots]; with none free it fails with slot.ErrNone and makes nothing. A failed
// setup removes the new worktree, teardown first, on app.Rollback's context, and reports the
// setup's error.
func (d *Dispatcher) AddReviewWorktree(ctx context.Context, f *job.Job, path, sha string) error {
	d, err := d.ForJob(f)
	if err != nil {
		return err
	}
	root := d.root()
	paths, err := d.Git.Worktrees(ctx, root)
	if err != nil {
		return err
	}
	if HasWorktree(paths, path) {
		head, err := d.Git.Run(ctx, path, "rev-parse", "HEAD")
		if err == nil && head == sha {
			return nil
		}
		if _, err := d.RemoveReviewWorktree(ctx, f, path); err != nil {
			return err
		}
	} else if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s exists and is not a worktree: remove it", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	n, err := d.claimSlot(ctx, path, f.ID())
	if err != nil {
		return fmt.Errorf("review worktree %s: %w", path, err)
	}
	if _, err := d.Git.Run(ctx, root, "worktree", "add", "--quiet", "--detach", path, sha); err != nil {
		return errors.Join(fmt.Errorf("add review worktree %s: %w", path, err), d.releaseSlot(path))
	}
	if len(d.Config.Setup) == 0 {
		return nil
	}
	plan := d.reviewPlan(f, path)
	plan.Slot = n
	if err := hook.Run(ctx, path, HookEnv(root, plan), d.Config.Setup, d.HookTimeout); err != nil {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		_, rerr := d.RemoveReviewWorktree(cleanup, f, path)
		return errors.Join(err, rerr)
	}
	return nil
}

// RemoveReviewWorktree removes job f's review worktree at path, running the project's teardown
// commands in it first, then frees its slot. A failed teardown never keeps the worktree: it comes
// back as note (teardownNote), and err is only a failure to remove it. A path git doesn't list is
// skipped, its slot freed.
func (d *Dispatcher) RemoveReviewWorktree(ctx context.Context, f *job.Job, path string) (note string, err error) {
	if d, err = d.ForJob(f); err != nil {
		return "", err
	}
	root := d.root()
	paths, err := d.Git.Worktrees(ctx, root)
	if err != nil {
		return "", err
	}
	if !HasWorktree(paths, path) {
		return "", d.releaseSlot(path)
	}
	if len(d.Config.Teardown) > 0 {
		note = teardownNote(d.teardown(ctx, d.reviewPlan(f, path)))
	}
	if err := d.Git.RemoveWorktree(ctx, root, path); err != nil {
		return note, err
	}
	return note, d.releaseSlot(path)
}
