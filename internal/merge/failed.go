package merge

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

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
// recorded before gh runs, so one that fails is also retried only FailedCheckEvery later. Like
// WatchMerge it returns a detail for the event log, which is always "": the move logs itself.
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
	if err := saveRecord(FailedRecordPath(data, id), FailedRecord{PR: f.PR, CheckedAt: now}); err != nil {
		return "", err
	}
	rc, err := w.Config.ForRepo(f.Repo)
	if err != nil {
		return "", fmt.Errorf("job %s: %w", f.ID(), err)
	}
	t := subject{ID: id, PR: f.PR, Job: f, cfg: rc}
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
	snap, err := w.snapshot(t, p)
	if err != nil {
		return "", err
	}
	t.snap = &snap
	if err := w.saveSnapshot(t); err != nil {
		return "", err
	}
	_, _, err = job.Transition(data, job.Request{
		Serial: id.Job, From: ticket.Failed, To: ticket.Done, Actor: ticket.Rotor, Detail: "PR merged outside rotor: " + t.PR,
	})
	return "", err
}
