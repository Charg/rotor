package tui

import (
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/job"
)

// heldCount is how many of a column's cards are held.
func (m *Model) heldCount(c column) int {
	n := 0
	for _, f := range c.cards {
		if _, ok := m.state().Held(f); ok {
			n++
		}
	}
	return n
}

// heldInfo is the detail pane's section on a held job: why, what it waits on, the paths it
// overlaps on, every leftover and what of it is unsafe, and for how long.
func (m *Model) heldInfo(f *job.Job) []string {
	w, ok := m.state().Held(f)
	if !ok {
		return nil
	}
	st, stale := stHeld, ""
	if w.Stale {
		st, stale = stDim, " (stale)"
	}
	head := glyphHeld + " held"
	if !w.Since.IsZero() {
		head += " " + age(m.now.Sub(w.Since))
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
