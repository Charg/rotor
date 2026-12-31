package action

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/slot"
)

// ReapStale removes what rep (reconcile.Stale) found with d (`rotor reap --stale --yes`): the
// safe items, and the unsafe ones too when force. Missing directories go first, one
// `git worktree prune` per repo (teardown can't run there); a job's leftovers go through Reap
// (teardown, its digest, its PR snapshot; it still refuses a job that has become active), a
// stale review worktree through RemoveReviewWorktree, a stale measure worktree through
// RemoveDetached and an orphan through RemoveOrphanWorktree, each with teardown first, and an
// orphaned slot record is freed (slot.Release). It returns one line per item, removed or skipped
// with the reason, and the failures joined. The caller holds the board lock.
func ReapStale(ctx context.Context, d *dispatch.Dispatcher, rep reconcile.StaleReport, force bool) ([]string, error) {
	var lines []string
	var errs []error
	failed := func(what string, err error) {
		lines = append(lines, what+": failed: "+err.Error())
		errs = append(errs, fmt.Errorf("%s: %w", what, err))
	}
	var take []reconcile.StaleItem
	for _, it := range rep.Items {
		if unsafe := it.Unsafe(); len(unsafe) > 0 && !force {
			lines = append(lines, it.String()+": skipped: "+strings.Join(unsafe, "; "))
			continue
		}
		take = append(take, it)
	}

	pruned := map[string]error{}
	for _, it := range take {
		if it.Kind != reconcile.StaleMissing {
			continue
		}
		err, done := pruned[it.Repo]
		if !done {
			err = d.PruneWorktrees(ctx, it.Repo)
			pruned[it.Repo] = err
		}
		if err != nil {
			failed(it.String(), err)
			continue
		}
		lines = append(lines, it.String()+": pruned")
	}

	for _, it := range take {
		switch it.Kind {
		case reconcile.StaleJob:
			_, line, err := Reap(ctx, d, it.Serial, dispatch.ReapOptions{})
			if err != nil {
				failed(cmp.Or(line, job.FormatSerial(it.Serial)), err)
				continue
			}
			lines = append(lines, line)
		case reconcile.StaleReview:
			note, err := d.RemoveReviewWorktree(ctx, it.Job, it.Path)
			if err != nil {
				failed(it.String(), err)
				continue
			}
			lines = append(lines, withNote(it.String()+": removed", note))
		case reconcile.StaleOrphan:
			note, err := d.RemoveOrphanWorktree(ctx, it.Repo, it.Path, it.Serial)
			if err != nil {
				failed(it.String(), err)
				continue
			}
			line := it.String() + ": removed"
			if it.Branch != "" {
				line += "; branch " + it.Branch + " kept"
			}
			lines = append(lines, withNote(line, note))
		case reconcile.StaleMeasure:
			note, err := removeMeasure(ctx, d, it)
			if err != nil {
				failed(it.String(), err)
				continue
			}
			lines = append(lines, withNote(it.String()+": removed", note))
		case reconcile.StaleSlot:
			if err := slot.Release(d.Config.Data, it.Slot); err != nil {
				failed(it.String(), err)
				continue
			}
			lines = append(lines, it.String()+": freed")
		}
	}
	return lines, errors.Join(errs...)
}

// removeMeasure removes a stale measure worktree in its repo (dispatch.RemoveDetached, owned by
// its goal; teardown first).
func removeMeasure(ctx context.Context, d *dispatch.Dispatcher, it reconcile.StaleItem) (string, error) {
	rc, err := d.Config.ForRepo(it.Repo)
	if err != nil {
		return "", err
	}
	return d.RemoveDetached(ctx, rc, it.Path, dispatch.GoalOwner(it.Goal))
}

// withNote is line with note, a teardown's failure, after it when there is one.
func withNote(line, note string) string {
	if note == "" {
		return line
	}
	return line + "; " + note
}
