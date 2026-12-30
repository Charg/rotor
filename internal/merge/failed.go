package merge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// FailedCheckEvery is how far apart WatchFailed reads a failed job's PR. A job can sit failed for
// weeks, and each check writes its record, which wakes a reconciler pass.
const FailedCheckEvery = 10 * time.Minute

// FailedRecord is when rotor last checked whether a failed job's PR was merged outside rotor. It
// lives at FailedRecordPath and is written only by a check.
type FailedRecord struct {
	// PR is the PR checked; a record of another PR counts as none.
	PR        string    `json:"pr"`
	CheckedAt time.Time `json:"checked_at"`
	// Note is the detail or error of the last check that had one to log, "" once a check has none.
	Note string `json:"note,omitempty"`
}

// FailedRecordPath is <data>/state/failed-pr/<NNNNN>-<NN>.json.
func FailedRecordPath(data string, id ticket.ID) string {
	return filepath.Join(data, home.State, "failed-pr", fmt.Sprintf("%05d-%02d.json", id.Job, id.Number))
}

// FailedCheckAt is when f's PR is next due a check (WatchFailed), read from its record without the
// network: the zero time when it was never checked. ok is false for a job with nothing to check:
// not failed, no PR recorded, or a kind that delivers no PR.
func FailedCheckAt(data string, f *job.Job) (at time.Time, ok bool) {
	if f.Status != ticket.Failed || f.PR == "" || f.Playbook().Deliverable != job.DeliverPR {
		return time.Time{}, false
	}
	// An unreadable record counts as none: the check writes it anew.
	rec, err := loadRecord[FailedRecord](FailedRecordPath(data, ticket.JobID(f.Serial)))
	if err != nil || rec.PR != f.PR {
		return time.Time{}, true
	}
	return rec.CheckedAt.Add(FailedCheckEvery), true
}

// FailedCheckDue reports whether f is a failed job whose PR is due a check at now (FailedCheckAt).
func FailedCheckDue(data string, f *job.Job, now time.Time) bool {
	at, ok := FailedCheckAt(data, f)
	return ok && !now.Before(at)
}

// WatchFailed moves a failed job to done when its recorded PR was merged outside rotor (a person
// merged it by hand), so its leftovers are reaped and its dependents unblock. An open or closed PR
// leaves the job failed. It does nothing for a job with no check due (FailedCheckDue). The check is
// recorded before gh runs, so one that fails is also retried only FailedCheckEvery later.
//
// The detail it returns for the event log says why a job whose PR was merged stays failed
// (keepWork); it is "" otherwise, as the move logs itself. A detail or an error is returned only
// when it differs from the last check's (FailedRecord.Note): a job can sit failed for weeks, and
// the caller logs each one.
func (w *Watcher) WatchFailed(ctx context.Context, id ticket.ID) (string, error) {
	if !id.IsJob() {
		return "", fmt.Errorf("%s is a ticket: a PR belongs to a job, not a ticket", id)
	}
	data, now := w.data(), w.now()
	f, err := job.Find(data, id.Job)
	if err != nil {
		return "", err
	}
	if !FailedCheckDue(data, f, now) {
		return "", nil
	}
	path := FailedRecordPath(data, id)
	rec, err := loadRecord[FailedRecord](path)
	if err != nil || rec.PR != f.PR {
		rec = FailedRecord{PR: f.PR}
	}
	rec.CheckedAt = now
	if err := saveRecord(path, rec); err != nil {
		return "", err
	}
	detail, err := w.checkFailed(ctx, f)
	note := detail
	if err != nil {
		note = err.Error()
	}
	if note == rec.Note {
		return "", nil
	}
	rec.Note = note
	return detail, errors.Join(err, saveRecord(path, rec))
}

// checkFailed reads failed job f's PR and, when it is merged, moves f to done, or says why it
// stays failed (see WatchFailed).
func (w *Watcher) checkFailed(ctx context.Context, f *job.Job) (string, error) {
	rc, err := w.Config.ForRepo(f.Repo)
	if err != nil {
		return "", fmt.Errorf("job %s: %w", f.ID(), err)
	}
	t := subject{ID: ticket.JobID(f.Serial), PR: f.PR, Job: f, cfg: rc}
	w = w.forJob(t)
	p, err := w.viewPR(ctx, t.PR)
	if err != nil {
		return "", err
	}
	switch p.State {
	case StateOpen, StateClosed:
		return "", nil
	case StateMerged:
	default:
		return "", fmt.Errorf("PR %s: unknown state %q", t.PR, p.State)
	}
	backup, held, err := w.keepWork(ctx, f, p.HeadRefOid)
	if err != nil {
		return "", fmt.Errorf("PR %s was merged outside rotor, but job %s stays failed: %w", t.PR, f.ID(), err)
	}
	if held != "" {
		return "PR " + t.PR + " was merged outside rotor, but the job stays failed: " + held, nil
	}
	snap, err := w.snapshot(t, p)
	if err != nil {
		return "", err
	}
	t.snap = &snap
	if err := w.saveSnapshot(t); err != nil {
		return "", err
	}
	detail := "PR merged outside rotor: " + t.PR
	if backup != "" {
		detail += "; the branch's commits the PR lacks are kept on " + backup
	}
	_, _, err = job.Transition(w.data(), job.Request{
		Serial: f.Serial, From: ticket.Failed, To: ticket.Done, Actor: ticket.Rotor, Detail: detail,
	})
	return "", err
}

// keepWork makes sure that moving failed job f to done loses nothing its PR, merged at head, never
// had: a retry can add work after the PR's head, and a done job is reaped without a backup, its
// work taken as merged. held says why f can't move yet: its worktree has uncommitted changes. When
// its branch has commits head lacks, or git can't tell, a backup branch (dispatch.BackupBranch) is
// left at its tip and named in backup; one an earlier try left there is reused.
func (w *Watcher) keepWork(ctx context.Context, f *job.Job, head string) (backup, held string, err error) {
	root := w.Config.Root
	plan := dispatch.JobPlanFor(w.Config, f)
	branch, worktree := or(f.Branch, plan.Branch), or(f.Worktree, plan.Worktree)
	paths, err := w.Git.Worktrees(ctx, root)
	if err != nil {
		return "", "", err
	}
	// A worktree git still lists whose directory is gone has nothing left to lose.
	if _, err := os.Stat(worktree); dispatch.HasWorktree(paths, worktree) && !errors.Is(err, fs.ErrNotExist) {
		dirty, err := w.Git.Dirty(ctx, worktree)
		if err != nil {
			return "", "", err
		}
		if dirty {
			return "", "its worktree " + worktree + " has uncommitted changes; commit or discard them", nil
		}
	}
	if ok, err := w.Git.BranchExists(ctx, root, branch); err != nil || !ok {
		return "", "", err
	}
	tip, err := w.Git.Rev(ctx, root, "refs/heads/"+branch)
	if err != nil {
		return "", "", err
	}
	if w.contains(ctx, head, tip) {
		return "", "", nil
	}
	for _, taken := range []bool{false, true} {
		backup = dispatch.BackupBranch(f.Serial, tip, taken)
		ok, err := w.Git.BranchExists(ctx, root, backup)
		if err != nil {
			return "", "", err
		}
		if !ok {
			break
		}
		if at, err := w.Git.Rev(ctx, root, "refs/heads/"+backup); err != nil {
			return "", "", err
		} else if at == tip {
			return backup, "", nil
		}
	}
	_, err = w.Git.Run(ctx, root, "branch", "--no-track", backup, tip)
	return backup, "", err
}

// contains reports whether commit head has commit tip in its history, fetching head when the main
// checkout lacks it (an update of the PR's branch on GitHub puts it ahead of the local one). Not
// knowing counts as no.
func (w *Watcher) contains(ctx context.Context, head, tip string) bool {
	root := w.Config.Root
	if head == "" {
		return false
	}
	if _, err := w.Git.Rev(ctx, root, head); err != nil {
		remote, err := w.Git.Remote(ctx, root)
		if err != nil || remote == "" {
			return false
		}
		fctx, cancel := context.WithTimeout(ctx, dispatch.FetchTimeout)
		defer cancel()
		if _, err := w.Git.Run(fctx, root, "fetch", "--quiet", "--no-tags", remote, head); err != nil {
			return false
		}
	}
	ok, err := w.Git.IsAncestor(ctx, root, tip, head)
	return err == nil && ok
}
