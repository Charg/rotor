package escalate

import (
	"fmt"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

// DetectPreviews returns the deliver-failed escalations the jobs' preview records (by job) call
// for at now: one per pending delivery of a job's preview whose tries have failed since at least
// DeliverFailedAfter before now, keyed by the job, its sha and first failure, like DetectShips'.
// Its Subject is "<NNNNN> <short sha>", Job the job's serial and Head the full sha; Repo is unset,
// which tells it from a ship escalation. A delivery that succeeds or is replaced by a newer
// head's, or a record the reap deleted, drops a pending one (Relay.Run). It is pure.
func DetectPreviews(recs map[ticket.ID]preview.Record, now time.Time) []Escalation {
	ids := make([]ticket.ID, 0, len(recs))
	for id := range recs {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b ticket.ID) int { return a.Job - b.Job })
	var out []Escalation
	for _, id := range ids {
		d := recs[id].Delivery
		if d == nil || d.Attempts == 0 || d.FirstFailure.IsZero() || now.Sub(d.FirstFailure) < DeliverFailedAfter {
			continue
		}
		subject := id.String() + " " + preview.Short(d.SHA)
		out = append(out, Escalation{Key: key(DeliverFailed, id.String()+" "+d.SHA, d.FirstFailure), Event: DeliverFailed,
			Subject: subject, Job: id.String(), Head: d.SHA, Since: d.FirstFailure, Tries: d.Attempts,
			Reason: oneLine(d.Error, tailMax)})
	}
	return out
}

// isPreview reports whether e is a preview escalation: a deliver-failed naming a job.
func (e Escalation) isPreview() bool { return e.Event == DeliverFailed && e.Job != "" }

// previewLine is a preview escalation's line.
func (e Escalation) previewLine() string {
	return fmt.Sprintf("rotor: %s %s (preview of job %s) - failing since %s (%d tries), rotor keeps retrying: %s - see rotor job show %s",
		e.Event, e.Subject, e.Job, e.Since.Local().Format("2006-01-02 15:04"), e.Tries, e.Reason, e.Job)
}

// previewEscalations is DetectPreviews over the data directory's preview records. A record that
// can't be read is left out with an error, unread reporting its job (every job when the records
// can't be listed).
func previewEscalations(data string, now time.Time) (_ []Escalation, unread func(job string) bool, errs []error) {
	recs, bad, err := preview.LoadAll(data)
	if err != nil {
		return nil, func(string) bool { return true }, []error{fmt.Errorf("preview escalations: %w", err)}
	}
	unreadable := map[string]bool{}
	for id, err := range bad {
		unreadable[id.String()] = true
		errs = append(errs, fmt.Errorf("preview %s escalations: %w", id, err))
	}
	return DetectPreviews(recs, now), func(job string) bool { return unreadable[job] }, errs
}
