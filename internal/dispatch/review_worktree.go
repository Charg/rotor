package dispatch

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/config"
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

// LandingWorktree is where an auto-accept verifies the commit it would push for job serial
// (merge.Verifier): <worktree_root>/<project>-<NNNNN>-review-landing, whether or not review
// worktrees are isolated. It is named as a review worktree, so ReviewWorktrees lists it and
// reap, a resume and leftovers treat it as one; create and remove it with AddReviewWorktree and
// RemoveReviewWorktree.
func LandingWorktree(cfg config.Config, serial int) string {
	return filepath.Join(cfg.WorktreeDir(), reviewPrefix(cfg, serial)+"-"+config.LandingName)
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

// AddReviewWorktree makes path a review worktree of job f detached at sha (AddDetached in f's repo,
// owned by f): setup runs with ROTOR_WORKTREE the review worktree and ROTOR_BRANCH the job's
// branch. A worktree already at path is kept when it is checked out at sha (a shared review
// worktree, isolate off), else replaced; a new one claims a slot first, failing with slot.ErrNone
// when none is free; a failed setup removes it on app.Rollback's context.
func (d *Dispatcher) AddReviewWorktree(ctx context.Context, f *job.Job, path, sha string) error {
	jd, err := d.ForJob(f)
	if err != nil {
		return err
	}
	return d.AddDetached(ctx, jd.Config, path, sha, JobOwner(f))
}

// RemoveReviewWorktree removes job f's review worktree at path (RemoveDetached in f's repo):
// teardown first, never keeping it, then its slot is freed. A path git doesn't list is skipped.
func (d *Dispatcher) RemoveReviewWorktree(ctx context.Context, f *job.Job, path string) (note string, err error) {
	jd, err := d.ForJob(f)
	if err != nil {
		return "", err
	}
	return d.RemoveDetached(ctx, jd.Config, path, JobOwner(f))
}
