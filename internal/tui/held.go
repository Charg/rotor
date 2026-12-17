package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// StaleDecision is how old the reconciler's last check may be before the board shows its holds as
// stale: nothing is reconciling.
const StaleDecision = 2 * time.Minute

// decision is the reconciler's latest decision: this board's own last pass when it hosts the
// reconciler and that pass is newer, else the record every board reads. Nil when there is none.
func (m *Model) decision() *reconcile.Record {
	rec := m.files.Decision
	if p := m.recon; p != nil && p.Err == nil && (rec == nil || p.At.After(rec.Checked)) {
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

// held returns the reconciler's hold on job f, if it holds f back. Held is derived from the
// decision; it is never written to a job.
func (m *Model) held(f *job.Job) (reconcile.Wait, bool) {
	return m.decision().Wait(ticket.JobID(f.Serial))
}

// staleDecision reports whether the decision is too old to trust.
func (m *Model) staleDecision() bool {
	d := m.decision()
	return d != nil && m.now.Sub(d.Checked) > StaleDecision
}

// heldText is a hold in a few words: "touches overlap 00003", "retrying at 15:04:05", a leftover
// hold's reason ("old worker t29j live: reap it, or fail and retry to resume"), a share's ("goal
// port at its share (2 of 4 workers); 1 free slot owed to other goals", reconcile.ShareReason) or a
// held goal's ("goal port held: budget").
func heldText(w reconcile.Wait) string {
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

// heldLine is the line a held card gets: amber, or dim and marked stale when nothing is
// reconciling. It is "" for a job that isn't held.
func (m *Model) heldLine(f *job.Job) string {
	w, ok := m.held(f)
	if !ok {
		return ""
	}
	text := glyphHeld + " held: " + heldText(w)
	if m.staleDecision() {
		return stDim.Render(text + " (stale)")
	}
	return stHeld.Render(text)
}

// heldCount is how many of a column's cards are held.
func (m *Model) heldCount(c column) int {
	n := 0
	for _, f := range c.cards {
		if _, ok := m.held(f); ok {
			n++
		}
	}
	return n
}

// heldInfo is the detail pane's section on a held job: why, what it waits on, the paths it
// overlaps on, every leftover and what of it is unsafe, and for how long.
func (m *Model) heldInfo(f *job.Job) []string {
	w, ok := m.held(f)
	if !ok {
		return nil
	}
	st, stale := stHeld, ""
	if m.staleDecision() {
		st, stale = stDim, " (stale)"
	}
	head := glyphHeld + " held"
	since := w.Since
	if since.IsZero() {
		since = m.decision().At
	}
	if !since.IsZero() {
		head += " " + age(m.now.Sub(since))
	}
	out := []string{st.Render(head+": "+w.Reason) + stDim.Render(stale)}
	for _, id := range w.On {
		bf := m.files.Jobs[id.Job]
		if bf == nil || !id.IsJob() {
			out = append(out, "  "+st.Render(id.String()))
			continue
		}
		out = append(out, "  "+st.Render(fmt.Sprintf("%s %s %s", bf.ID(), bf.Status, bf.Title())))
	}
	if len(w.Paths) > 0 {
		out = append(out, "  "+stDim.Render("paths ")+strings.Join(w.Paths, ", "))
	}
	for i, l := range w.Left {
		head := "left   "
		if i > 0 {
			head = "       "
		}
		out = append(out, "  "+stDim.Render(head)+l)
	}
	if len(w.Unsafe) > 0 {
		out = append(out, "  "+stDim.Render("unsafe ")+strings.Join(w.Unsafe, ", "))
	}
	return out
}
