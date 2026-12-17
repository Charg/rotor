package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Text selection in the right-hand pane. The board keeps the mouse, so it selects text itself:
// a left press in a text region (the job view's viewport, the detail pane's body) starts a
// selection, motion with the button held extends it, and a release without motion is a plain
// click. The selection is held in content coordinates (a line of the region's content and a
// display column), so it survives re-renders and scrolling. Render records each region it draws
// (textRegion) and clears a selection whose region it no longer draws or whose content is another
// job's or entry's (textRegion.key).

// selRegion is a region of text a selection can be in.
type selRegion int

const (
	regionView   selRegion = iota + 1 // the job view's viewport
	regionDetail                      // the detail pane's body
)

// textRegion is a text region as the last Render drew it: lines (styled) from content line off
// at (x0, y0), w cells wide and h lines tall. key names what the content is (a job's entry, a
// card's pane), so a selection is dropped when the region shows something else.
type textRegion struct {
	x0, y0, w, h int
	off          int
	lines        []string
	key          string
}

// selPoint is a cell of a region's content: a line index and a display column.
type selPoint struct{ line, col int }

// selection is the selected text: from anchor to cursor, both cells included. shown is set once
// it has an extent (the pointer moved, or a double or triple click); a press alone selects
// nothing. dragging is set while the left button is held.
type selection struct {
	region         selRegion
	key            string
	anchor, cursor selPoint
	shown          bool
	dragging       bool
}

// lastPress is the previous press in a region, for double and triple clicks.
type lastPress struct {
	region selRegion
	key    string
	at     selPoint
	when   time.Time
	n      int
}

// multiClick is how soon a second press on the same cell counts as a double click.
const multiClick = 400 * time.Millisecond

// span returns the selection's first and last cell, in content order.
func (s selection) span() (selPoint, selPoint) {
	a, b := s.anchor, s.cursor
	if b.line < a.line || b.line == a.line && b.col < a.col {
		a, b = b, a
	}
	return a, b
}

// active reports whether there is a selection to draw and copy.
func (s selection) active() bool { return s.region != 0 && s.shown }

// clearSelection drops the selection.
func (m *Model) clearSelection() { m.pick = selection{} }

// addRegion records a text region Render drew, and its hit.
func (m *Model) addRegion(id selRegion, r textRegion) {
	if m.regions == nil {
		m.regions = map[selRegion]textRegion{}
	}
	m.regions[id] = r
	if id == regionDetail && r.h > 0 {
		m.addHit(r.x0, r.y0, r.x0+r.w, r.y0+r.h, target{kind: hitDetail})
	}
}

// checkSelection drops a selection whose region the last Render didn't draw, or drew with other
// content.
func (m *Model) checkSelection() {
	if m.pick.region == 0 {
		return
	}
	if r, ok := m.regions[m.pick.region]; !ok || r.key != m.pick.key {
		m.clearSelection()
	}
}

// regionAt returns the text region at (x, y) and the content cell under it.
func (m *Model) regionAt(x, y int) (selRegion, selPoint, bool) {
	for id, r := range m.regions {
		if x >= r.x0 && x < r.x0+r.w && y >= r.y0 && y < r.y0+r.h && len(r.lines) > 0 {
			return id, m.pointIn(id, r, y-r.y0, x-r.x0), true
		}
	}
	return 0, selPoint{}, false
}

// pointIn is the content cell at row dy and column dx of region id, clamped to its content.
func (m *Model) pointIn(id selRegion, r textRegion, dy, dx int) selPoint {
	off := r.off
	if id == regionView {
		off = m.vp.YOffset()
	}
	line := min(max(off+dy, 0), len(r.lines)-1)
	return selPoint{line: line, col: min(max(dx, 0), max(r.w-1, 0))}
}

// press handles a left press: in a text region it starts a selection (two presses on the same
// cell select a word, three the line); anywhere else it drops the selection and is a click.
func (m *Model) press(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return m.click(msg)
	}
	if m.mode == modeBoard && !m.filtering {
		if t, ok := m.hitAt(msg.X, msg.Y); ok && (t.kind == hitViewport || t.kind == hitDetail) {
			if id, p, ok := m.regionAt(msg.X, msg.Y); ok {
				m.startSelection(id, p)
				return m, nil
			}
		}
	}
	m.clearSelection()
	return m.click(msg)
}

// startSelection starts a selection at p in region id, counting repeated presses on the cell.
func (m *Model) startSelection(id selRegion, p selPoint) {
	r := m.regions[id]
	now := m.opts.Now()
	n := 1
	if lp := m.press0; lp.region == id && lp.key == r.key && lp.at == p && now.Sub(lp.when) <= multiClick {
		n = lp.n%3 + 1
	}
	m.press0 = lastPress{region: id, key: r.key, at: p, when: now, n: n}
	m.pick = selection{region: id, key: r.key, anchor: p, cursor: p, dragging: true}
	plain := ansi.Strip(r.lines[p.line])
	switch n {
	case 2:
		from, to := wordAt(plain, p.col)
		m.pick.anchor.col, m.pick.cursor.col, m.pick.shown = from, max(to-1, from), true
	case 3:
		m.pick.anchor.col, m.pick.cursor.col, m.pick.shown = 0, max(ansi.StringWidth(plain)-1, 0), true
	}
}

// wordAt returns the cells [from, to) of the word of plain under column col: a run of non-space
// characters, or the one cell when col is on a space or past the end.
func wordAt(plain string, col int) (int, int) {
	type cell struct {
		x, w  int
		space bool
	}
	var cells []cell
	x := 0
	for _, r := range plain {
		w := max(ansi.StringWidth(string(r)), 1)
		cells = append(cells, cell{x, w, r == ' ' || r == '\t'})
		x += w
	}
	i := slices.IndexFunc(cells, func(c cell) bool { return col >= c.x && col < c.x+c.w })
	if i < 0 || cells[i].space {
		return col, col + 1
	}
	from, to := i, i
	for from > 0 && !cells[from-1].space {
		from--
	}
	for to < len(cells)-1 && !cells[to+1].space {
		to++
	}
	return cells[from].x, cells[to].x + cells[to].w
}

// drag extends a selection while the left button is held. Above or below the job view's
// viewport it scrolls one line per event.
func (m *Model) drag(msg tea.MouseMotionMsg) (tea.Model, tea.Cmd) {
	if !m.pick.dragging {
		return m, nil
	}
	r, ok := m.regions[m.pick.region]
	if !ok || len(r.lines) == 0 {
		return m, nil
	}
	dy := msg.Y - r.y0
	if m.pick.region == regionView {
		switch {
		case dy < 0:
			m.vp.ScrollUp(1)
			dy = 0
		case dy >= r.h:
			m.vp.ScrollDown(1)
			dy = r.h - 1
		}
	}
	p := m.pointIn(m.pick.region, r, min(max(dy, 0), max(r.h-1, 0)), msg.X-r.x0)
	m.pick.cursor = p
	if p != m.pick.anchor {
		m.pick.shown = true
	}
	return m, nil
}

// release ends a drag and copies the selection. A press that never moved selected nothing: it was
// a click, and copies nothing.
func (m *Model) release(tea.MouseReleaseMsg) (tea.Model, tea.Cmd) {
	if !m.pick.dragging {
		return m, nil
	}
	m.pick.dragging = false
	if !m.pick.shown {
		m.clearSelection()
		return m, nil
	}
	// The selection stays drawn until esc or a click elsewhere clears it.
	return m, m.copyText(m.selectedText(), "")
}

// selectedText is the selection's text: ANSI stripped, each line's trailing spaces trimmed, lines
// joined with newlines. It is "" with no selection.
func (m *Model) selectedText() string {
	if !m.pick.active() {
		return ""
	}
	r, ok := m.regions[m.pick.region]
	if !ok || r.key != m.pick.key {
		return ""
	}
	a, b := m.pick.span()
	var out []string
	for l := a.line; l <= b.line && l < len(r.lines); l++ {
		plain := ansi.Strip(r.lines[l])
		from, to := selCols(a, b, l, ansi.StringWidth(plain))
		out = append(out, strings.TrimRight(ansi.Cut(plain, from, to), " "))
	}
	return strings.Join(out, "\n")
}

// selCols are the cells [from, to) of line l (w cells wide) that the span a..b covers.
func selCols(a, b selPoint, l, w int) (int, int) {
	from, to := 0, w
	if l == a.line {
		from = a.col
	}
	if l == b.line {
		to = min(b.col+1, w)
	}
	return from, to
}

// highlight draws the selection over lines, the content of region id showing key.
func (m *Model) highlight(id selRegion, key string, lines []string) []string {
	if !m.pick.active() || m.pick.region != id || m.pick.key != key {
		return lines
	}
	a, b := m.pick.span()
	out := slices.Clone(lines)
	for l := max(a.line, 0); l <= b.line && l < len(out); l++ {
		w := ansi.StringWidth(out[l])
		from, to := selCols(a, b, l, w)
		if from >= to {
			continue
		}
		s := out[l]
		out[l] = ansi.Cut(s, 0, from) + ansi.ResetStyle + stSelect.Render(ansi.Strip(ansi.Cut(s, from, to))) + ansi.Cut(s, to, w)
	}
	return out
}

// viewEntryKey names the job view's open entry, for its region.
func (m *Model) viewEntryKey() string { return fmt.Sprintf("view %d/%d", m.viewing, m.viewIdx) }

// detailKey names the detail pane's content, for its region.
func (m *Model) detailKey() string { return fmt.Sprintf("detail %s %v", m.sel, m.expanded) }
