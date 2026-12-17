package tui

import (
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

// autoAccept reports whether merging job f lands by auto-accept: its repo has merge_policy local,
// local_push and local_accept auto.
func (m *Model) autoAccept(f *job.Job) bool {
	return f.Status == ticket.Merging && m.repoConfig(f).AutoAccept()
}

// autoStatus is why merging job f, under auto-accept, hasn't landed yet (merge.AutoStatus of its
// merge record's progress in this stay in merging); ok is false for any other job.
func (m *Model) autoStatus(f *job.Job) (merge.PRStatus, bool) {
	if !m.autoAccept(f) {
		return merge.PRStatus{}, false
	}
	a, ok := m.files.Autos[f.Serial]
	if !ok || a.Round != merge.MergingRound(m.files.Events, f.ID()) {
		return merge.AutoStatus(nil), true
	}
	return merge.AutoStatus(&a), true
}

// autoLine is the card's auto-accept state: the status's glyph and text, coloured by its tone, or
// "".
func (m *Model) autoLine(f *job.Job) string {
	st, ok := m.autoStatus(f)
	if !ok {
		return ""
	}
	return toneStyles[st.Tone].Render(toneGlyph(st.Tone) + " " + st.Text())
}
