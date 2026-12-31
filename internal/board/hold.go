package board

import (
	"strings"
	"time"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// StaleDecision is how old the reconciler's last check may be before its holds are stale: nothing
// is reconciling.
const StaleDecision = 2 * time.Minute

// Decision is the reconciler's latest decision: Pass when the front end hosts the reconciler and
// that pass is newer, else the record every front end reads. Nil when there is none.
func (s *State) Decision() *reconcile.Record {
	rec := s.Files.Decision
	if p := s.Pass; p != nil && p.Err == nil && (rec == nil || p.At.After(rec.Checked)) {
		at := p.At
		if rec != nil && sameWaits(rec.Waiting, p.Waiting) {
			at = rec.At
		}
		return &reconcile.Record{At: at, Checked: p.At, Waiting: p.Waiting}
	}
	return rec
}

func sameWaits(a, b []reconcile.Wait) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Kind != b[i].Kind || a[i].Reason != b[i].Reason {
			return false
		}
	}
	return true
}

// DecisionStale reports whether the decision is too old to trust (StaleDecision).
func (s *State) DecisionStale() bool {
	d := s.Decision()
	return d != nil && s.Now.Sub(d.Checked) > StaleDecision
}

// Hold is why the reconciler holds a job back. It is derived from the decision, never written to
// the job.
type Hold struct {
	// Wait is the reconciler's wait, with Since filled in from the decision when it has none.
	reconcile.Wait
	// Text is the hold in a few words: "touches overlap 00003", "retrying at 15:04:05", else the
	// wait's Reason: a leftover hold's ("old worker t29j live: reap it, or fail and retry to
	// resume"), a share's ("goal port at its share (2 of 4 workers); 1 free slot owed to other
	// goals", reconcile.ShareReason) or a held goal's ("goal port held: budget").
	Text string
	// Stale is set when the decision is too old to trust.
	Stale bool
}

// Held is the reconciler's hold on job f, if it holds f back.
func (s *State) Held(f *job.Job) (Hold, bool) {
	d := s.Decision()
	w, ok := d.Wait(ticket.JobID(f.Serial))
	if !ok {
		return Hold{}, false
	}
	if w.Since.IsZero() {
		w.Since = d.At
	}
	return Hold{Wait: w, Text: holdText(w), Stale: s.DecisionStale()}, true
}

func holdText(w reconcile.Wait) string {
	switch w.Kind {
	case reconcile.WaitOverlap:
		ids := make([]string, len(w.On))
		for i, id := range w.On {
			ids[i] = id.String()
		}
		return "touches overlap " + strings.Join(ids, " ")
	case reconcile.WaitBackoff:
		return "retrying at " + w.Until.Format(time.TimeOnly)
	}
	return w.Reason
}

// leftover reports whether an earlier worker of f left something behind that holds it back and can
// be reaped: by the front end's own last pass when it hosts the reconciler, else by the decision.
func (s *State) leftover(f *job.Job) bool {
	if s.Pass == nil {
		w, ok := s.Held(f)
		return ok && w.Kind == reconcile.WaitLeftover
	}
	id := ticket.JobID(f.Serial)
	for _, w := range s.Pass.Waiting {
		if w.ID == id && w.Kind == reconcile.WaitLeftover {
			return true
		}
	}
	return false
}
