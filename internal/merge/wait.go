package merge

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// WaitingOn lists the jobs in f's merges_after that aren't done, in order: while there are any, f
// doesn't merge. A job that no longer exists counts as not done, so a person sees it; a
// superseded one counts as done once all its replacements are (job.Resolved).
func WaitingOn(data string, f *job.Job) ([]int, error) {
	if len(f.MergesAfter) == 0 {
		return nil, nil
	}
	store, err := job.Load(data)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, n := range f.MergesAfter {
		if !job.Resolved(n, store.Get) {
			out = append(out, n)
		}
	}
	return out, nil
}

// WaitingText names the jobs a merging job waits on: "00012, 00013".
func WaitingText(serials []int) string {
	ids := make([]string, len(serials))
	for i, n := range serials {
		ids[i] = job.FormatSerial(n)
	}
	return strings.Join(ids, ", ")
}

// WaitError refuses to merge a job whose merges_after aren't all done.
type WaitError struct {
	ID      ticket.ID
	Waiting []int
}

func (e *WaitError) Error() string {
	return fmt.Sprintf("job %s merges after %s, not done yet: it can't merge before them", e.ID, WaitingText(e.Waiting))
}

// trackWait notes, in t's merge record (MergeRecord.WaitingOn), when t starts and stops waiting
// on the jobs in its merges_after (t.waiting), and says so for the event log once each: "waiting
// on 00012" and "00012 done: rerunning failed checks". When the wait ends it forgets which head's
// failed checks were rerun, so checkPR reruns them once as for a fresh head, and, under
// merge_policy auto with a PR open, enables auto-merge, which open held back.
func (w *Watcher) trackWait(ctx context.Context, t subject, target Target) (string, error) {
	data := w.data()
	path := MergeRecordPath(data, t.ID)
	rec, err := loadRecord[MergeRecord](path)
	if err != nil {
		return "", err
	}
	now := serialStrings(t.waiting)
	if slices.Equal(rec.WaitingOn, now) {
		return "", nil
	}
	was := rec.WaitingOn
	rec.WaitingOn = now
	if len(now) > 0 {
		if err := saveRecord(path, rec); err != nil {
			return "", err
		}
		if len(was) > 0 {
			return "", nil // still waiting, on fewer jobs
		}
		return "waiting on " + WaitingText(t.waiting), nil
	}
	detail := strings.Join(was, ", ") + " done"
	if target.Policy != config.MergeLocal {
		detail += ": rerunning failed checks"
		checks, err := loadChecksRecord(data, t.ID)
		if err != nil {
			return "", err
		}
		checks.Head, checks.Rerun, checks.Since = "", false, time.Time{}
		if err := saveChecksRecord(data, t.ID, checks); err != nil {
			return "", err
		}
		if target.Policy == config.MergeAuto && t.PR != "" {
			detail += "; " + w.enableAuto(ctx, t.PR, target.Base, t.CommitTitle)
		}
	}
	return detail, saveRecord(path, rec)
}

func serialStrings(serials []int) []string {
	if len(serials) == 0 {
		return nil
	}
	out := make([]string, len(serials))
	for i, n := range serials {
		out[i] = job.FormatSerial(n)
	}
	return out
}
