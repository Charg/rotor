package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

// Mouse support. Render records what it draws where as hits; a click or wheel event looks up the
// innermost hit under the pointer and acts on its target, the way the matching key would.

// hitKind is what a hit is.
type hitKind int

const (
	hitColumn   hitKind = iota + 1 // a whole board column (wheel); col -1 is the narrow list
	hitHeader                      // a column's heading
	hitCard                        // a card (id)
	hitCheck                       // a card's checklist row: ticket idx of job id
	hitRef                         // a blocker or held reference to the card id
	hitHint                        // a footer key hint (key)
	hitViewList                    // the job view's list (wheel)
	hitViewRow                     // a job view list row (idx)
	hitViewport                    // the job view's viewport (wheel)
	hitPR                          // a card's PR line: opens job id's PR
	hitRole                        // a project terminal's state (key is its role): focuses it
	hitInbox                       // the header's inbox badge
)

// target is what a hit acts on.
type target struct {
	kind   hitKind
	id     ticket.ID
	idx    int
	col    int
	status ticket.Status
	inbox  bool
	key    string
}

// hit is a target and the cells it covers: x0 ≤ x < x1, y0 ≤ y < y1. Hits recorded later are
// drawn on top of earlier ones and win.
type hit struct {
	x0, y0, x1, y1 int
	t              target
}

func (m *Model) addHit(x0, y0, x1, y1 int, t target) {
	m.hits = append(m.hits, hit{x0, y0, x1, y1, t})
}

// addLineHits records per-line hits (x relative to the line, w wide at most) for lines drawn from
// (x0, y0).
func (m *Model) addLineHits(lines [][]hit, x0, y0, w int) {
	for i, hs := range lines {
		for _, h := range hs {
			m.addHit(x0+h.x0, y0+i, x0+min(h.x1, w), y0+i+1, h.t)
		}
	}
}

// hintHits records the clickable footer hints, laid out from x0 one " · " apart, up to x w.
func (m *Model) hintHits(hints []string, x0, w, y int) {
	x := x0
	for _, h := range hints {
		hw := ansi.StringWidth(h)
		if k, ok := hintKey(h); ok && x < w {
			m.addHit(x, y, min(x+hw, w), y+1, target{kind: hitHint, key: k})
		}
		x += hw + 3
	}
}

// hintKey is the key a footer hint names, if clicking it can act as that key: "r ready" is r,
// "esc back" esc; "←→↑↓ move" is no single key.
func hintKey(h string) (string, bool) {
	k, rest, _ := strings.Cut(h, " ")
	if k2, _, _ := strings.Cut(rest, " "); k == "g" && len([]rune(k2)) == 1 {
		// "g m mgmt" shows while g is pending: clicking it is the second key. "g go to" is g.
		k = k2
	}
	switch k {
	case "enter", "esc", "tab":
		return k, true
	}
	return k, len([]rune(k)) == 1 && !strings.ContainsAny(k, "←→↑↓")
}

// hitAt returns the innermost target at (x, y), of one of kinds if any are given.
func (m *Model) hitAt(x, y int, kinds ...hitKind) (target, bool) {
	for _, h := range slices.Backward(m.hits) {
		if x >= h.x0 && x < h.x1 && y >= h.y0 && y < h.y1 && (len(kinds) == 0 || slices.Contains(kinds, h.t.kind)) {
			return h.t, true
		}
	}
	return target{}, false
}

// keyMsg is the key press a key name (as KeyPressMsg.String spells it) stands for.
func keyMsg(k string) tea.KeyPressMsg {
	switch k {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEsc}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	}
	r := []rune(k)[0]
	return tea.KeyPressMsg{Code: r, Text: k}
}

// mouseHint is the footer hint for the mouse toggle and its state.
func (m *Model) mouseHint() string {
	if m.mouseOff {
		return "M mouse off"
	}
	return "M mouse on"
}

// click handles a left click.
func (m *Model) click(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft || m.mode != modeBoard || m.filtering {
		return m, nil
	}
	t, ok := m.hitAt(msg.X, msg.Y)
	if !ok {
		return m, nil
	}
	switch t.kind {
	case hitHint:
		return m.handleKey(keyMsg(t.key))
	case hitHeader:
		if t.status == ticket.Done && !t.inbox {
			m.showDone = !m.showDone
			m.fixSelection()
		}
	case hitCard:
		if m.sel == t.id {
			m.openView()
			return m, nil
		}
		m.sel = t.id
		return m, m.readSelected()
	case hitCheck:
		m.sel = t.id
		m.openAt(t.id.Job, t.idx)
	case hitRef:
		m.jumpTo(t.id)
		return m, m.readSelected()
	case hitPR:
		m.sel = t.id
		if f := m.files.Jobs[t.id.Job]; f != nil {
			return m, m.openPR(f)
		}
	case hitRole:
		return m, m.focusRole(t.key)
	case hitInbox:
		if cs := m.openConcerns(); len(cs) > 0 {
			m.jumpToConcern(cs[0].ID)
			return m, m.readSelected()
		}
	case hitViewRow:
		if t.idx != m.viewIdx {
			m.moveView(t.idx - m.viewIdx)
		}
	}
	return m, nil
}

// jumpTo selects the card of job id, showing the done column or drafts if it is hidden there.
func (m *Model) jumpTo(id ticket.ID) {
	f := m.files.Jobs[id.Job]
	if f == nil {
		m.fail(fmt.Errorf("%s: no such job", id))
		return
	}
	switch f.Status {
	case ticket.Done:
		m.showDone = true
	case ticket.Draft:
		m.showDrafts = true
	}
	if !m.matches(f) {
		m.filter.SetValue("")
	}
	m.sel = ticket.JobID(f.Serial)
	m.fixSelection()
}

// jumpToConcern selects concern id's card, clearing a filter that hides it.
func (m *Model) jumpToConcern(id ticket.ID) {
	for _, t := range m.openConcerns() {
		if t.ID == id && !m.matchesConcern(t) {
			m.filter.SetValue("")
		}
	}
	m.sel = id
	m.fixSelection()
}

// wheel scrolls what is under the pointer: a board column (by moving the cursor through it), the
// job view's list, or its viewport.
func (m *Model) wheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	if m.mode != modeBoard {
		return m, nil
	}
	d := 0
	switch msg.Button {
	case tea.MouseWheelDown:
		d = 1
	case tea.MouseWheelUp:
		d = -1
	default:
		return m, nil
	}
	// The wheel acts on the area, not on the card or row under it.
	t, ok := m.hitAt(msg.X, msg.Y, hitColumn, hitViewList, hitViewport)
	if !ok {
		return m, nil
	}
	before := m.sel
	switch t.kind {
	case hitViewport:
		if d > 0 {
			m.vp.ScrollDown(wheelLines)
		} else {
			m.vp.ScrollUp(wheelLines)
		}
	case hitViewList:
		m.moveView(d)
	case hitColumn:
		if t.col < 0 {
			m.moveRow(d)
		} else {
			m.scrollColumn(t.col, d)
		}
	}
	if m.sel != before {
		return m, m.readSelected()
	}
	return m, nil
}

// wheelLines is how far one wheel notch scrolls the viewport.
const wheelLines = 3

// scrollColumn moves the cursor d cards through board column col (as columns() lists them),
// staying in that column; a cursor elsewhere lands on its first or last card.
func (m *Model) scrollColumn(col, d int) {
	cols := m.columns()
	if col >= len(cols) || cols[col].collapsed {
		return
	}
	ids := cols[col].ids()
	if len(ids) == 0 {
		return
	}
	i := slices.Index(ids, m.sel)
	switch {
	case i < 0 && d > 0:
		i = 0
	case i < 0:
		i = len(ids) - 1
	default:
		i = min(max(i+d, 0), len(ids)-1)
	}
	m.sel = ids[i]
}
