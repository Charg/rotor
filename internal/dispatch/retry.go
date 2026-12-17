package dispatch

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// RetryFeedbackNote introduces, in a resumed retry's first prompt, the revision feedback that was
// waiting for the job's worker when it failed (ticket.FeedbackPath).
const RetryFeedbackNote = "Feedback that was waiting for the worker before you when the job failed. The feedback:"

// CommentsHeading is the spec section a person leaves notes for a retried job's worker under.
const CommentsHeading = "Comments"

// PromptRetry is the retry note of a resumed job's first prompt (ResumeJob).
type PromptRetry struct {
	// Stage is the status the job's last move into failed came from (job.FailedFrom), "" when the
	// event log has no failure.
	Stage string
	// Detail is that failure's event detail: why it failed.
	Detail string
	// Comments is the spec's ## Comments section, "" when it has none.
	Comments string
	// Report is the review report's path when the job failed at review, else "".
	Report string
	// Interrupted is set when the job didn't fail: a usage limit interrupted the worker before
	// and its session couldn't carry on afterwards (ReplaceJob).
	Interrupted bool
}

// ReplaceDetail starts the detail of a replacement's in-progress → in-progress update (ReplaceJob).
// Unlike RedispatchDetail it counts as no redispatch.
const ReplaceDetail = "replace"

// ReplaceJob starts a new worker on an in-progress job whose live worker a usage limit left with a
// session that can't carry on (internal/limit): it closes the old worker, keeps the branch and
// worktree, gives the new worker a fresh session and a retry note saying a usage limit
// interrupted the one before (PromptRetry.Interrupted), and logs an update whose detail starts with
// ReplaceDetail, followed by reason (which names the old worker and session) and the new worker
// and session. It counts as no redispatch and no attempt. A failure undoes the new worker.
func (d *Dispatcher) ReplaceJob(ctx context.Context, serial int, reason string) (Result, error) {
	return d.startJob(ctx, serial, start{mode: modeReplace, reason: reason})
}

// retryNote builds job f's retry note from the event log and its spec. report is the review
// report's path, used only when the job failed at review.
func (d *Dispatcher) retryNote(f *job.Job, report string) (*PromptRetry, error) {
	evs, err := events.Read(d.data())
	if err != nil {
		return nil, err
	}
	r := &PromptRetry{Stage: string(job.FailedFrom(evs, f.Serial)), Comments: Section(f.Body, CommentsHeading)}
	id := f.ID()
	for _, e := range evs {
		if e.Ticket == id && e.To == string(ticket.Failed) && e.From != string(ticket.Failed) {
			r.Detail = e.Detail
		}
	}
	if ticket.Status(r.Stage) == ticket.Review {
		r.Report = report
	}
	return r, nil
}

// clearReviews removes job f's review worktrees (RemoveReviewWorktree, teardown first) and returns
// a note for each teardown that failed.
func (d *Dispatcher) clearReviews(ctx context.Context, f *job.Job) ([]string, error) {
	paths, err := d.Git.Worktrees(ctx, d.root())
	if err != nil {
		return nil, err
	}
	var notes []string
	var errs []error
	for _, p := range ReviewWorktrees(d.Config, f.Serial, paths) {
		note, err := d.RemoveReviewWorktree(ctx, f, p)
		errs = append(errs, err)
		if note != "" {
			notes = append(notes, note)
		}
	}
	return notes, errors.Join(errs...)
}

// Section returns the text of body's first "## heading" section, trimmed, up to the next "# " or
// "## " heading outside fenced code; "" when there is none.
func Section(body []byte, heading string) string {
	var lines []string
	in, fenced, found := false, false, false
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if !fenced && (strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ")) {
			if in {
				break
			}
			if h, ok := strings.CutPrefix(line, "## "); ok && strings.TrimSpace(h) == heading {
				in, found = true, true
			}
			continue
		}
		if in {
			lines = append(lines, line)
		}
	}
	if !found {
		return ""
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
