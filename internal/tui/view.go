package tui

import (
	"bufio"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/ticket"
)

// NarrowWidth is the width below which the board stacks its columns into one list.
const NarrowWidth = 110

// minGapHeight is the shortest board that keeps a blank line between the header block (header,
// banners, filter) and the content; a shorter one gives the row to the content.
const minGapHeight = 12

// The board's styles, built from the active theme's slots by applyTheme (theme.go).
var (
	stBold, stDim, stColHead, stJob, stCursor, stBlocker, stHeld, stStruck lipgloss.Style
	stErrText, stOK, stWarnBand, stErrBand, stPaneTitle                    lipgloss.Style
	stText, stInfo, stWarn, stBorder                                       lipgloss.Style

	// stSurface is the selected card's and the callout's background (onSurface): the theme's
	// Surface slot, or no background when the theme has none.
	stSurface lipgloss.Style
	// stPill is a heading on the accent's background; stKey a footer hint's key.
	stPill, stKey lipgloss.Style
	// stRailWarn, stRailInfo and stRailMuted are the attention list's section rails (group.rail).
	stRailWarn, stRailInfo, stRailMuted lipgloss.Style
	// stSelect is selected text in the right-hand pane (select.go).
	stSelect lipgloss.Style

	phaseStyles map[hc.Phase]lipgloss.Style
)

// View renders the board.
func (m *Model) View() tea.View {
	v := tea.NewView(m.Render())
	v.AltScreen = true
	if !m.mouseOff {
		v.MouseMode = tea.MouseModeCellMotion
	}
	v.WindowTitle = "rotor " + m.opts.Project
	return v
}

// Render returns the board as text, exactly m.height lines of at most m.width cells.
func (m *Model) Render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	w := m.width
	m.hits = m.hits[:0]
	clear(m.regions)
	defer m.checkSelection()
	var top []string
	top = append(top, m.header(w))
	top = append(top, m.banners(w)...)
	if m.filtering || m.filter.Value() != "" {
		top = append(top, fit(m.filter.View(), w))
	}
	if m.goalFilter != "" {
		top = append(top, m.goalFilterLine(w))
	}
	if m.height >= minGapHeight {
		top = append(top, "")
	}
	esc, mgmtX := m.escalationLine(w)
	foot := append(esc, m.footer(w, m.height-2), m.statusBar(w))

	rest := m.height - len(top) - len(foot)
	var detail []string
	onBoard := m.viewing == 0 && !m.helpOpen && !m.inboxOpen && !m.goalsOpen && m.showDetail && m.selectedJob() != nil
	var board []string
	if pane := m.modalPane(w, rest-1); pane != nil {
		detail = pane
		rest -= len(detail)
	} else if onBoard && !m.kanban && w >= NarrowWidth && rest > 1 {
		// The attention list on the left, the detail pane on the right, both full height, a
		// divider and a space between them.
		lw := listWidth(w)
		list := m.attention(lw, rest, len(top))
		pane := m.detail(lw+paneGap, w-lw-paneGap, rest, len(top), true)
		divider := stBorder.Render("│") + " "
		board = make([]string, rest)
		for i := range board {
			l := ""
			if i < len(list) {
				l = list[i]
			}
			board[i] = fit(l, lw) + divider + pane[i]
		}
		rest = 0
	} else if onBoard && rest >= 10 {
		dh := m.detailHeight(w, rest)
		rest -= dh
		detail = m.detail(0, w, dh, len(top)+rest, false)
	}
	if rest > 0 {
		switch {
		case m.helpOpen:
			board = m.helpView(w, rest, len(top))
		case m.viewing != 0:
			board = m.jobView(w, rest, len(top))
		case m.goalsOpen:
			board = m.goalsView(w, rest, len(top))
		case m.inboxOpen:
			board = m.inboxView(w, rest, len(top))
		case !m.kanban:
			board = m.attention(w, rest, len(top))
		case w < NarrowWidth:
			board = m.stacked(w, rest, len(top))
		default:
			board = m.board(w, rest, len(top))
		}
		for len(board) < rest {
			board = append(board, "")
		}
	}
	lines := append(top, board...)
	lines = append(lines, detail...)
	if y := len(lines); len(esc) > 0 && mgmtX[1] > mgmtX[0] && y < m.height {
		m.addHit(mgmtX[0], y, mgmtX[1], y+1, target{kind: hitRole, key: hc.RoleMgmt})
	}
	lines = append(lines, foot...)
	if len(lines) > m.height {
		lines = lines[:m.height]
	}
	for i := range lines {
		lines[i] = fit(lines[i], w)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) banners(w int) []string {
	var out []string
	band := func(st lipgloss.Style, label, text string) {
		out = append(out, st.Render(fit(" "+label+"  "+text, w)))
	}
	if m.opts.ReadOnly {
		band(stWarnBand, "READ-ONLY", "another board or rotor command holds "+lock.Board+"; this one only watches")
	}
	if m.files.Paused != nil {
		band(stWarnBand, "PAUSED", m.pausedBand())
	}
	if m.files.Limit != nil {
		band(stWarnBand, "LIMITED", m.files.Limit.String()+" · no agent starts; rotor resume clears it")
	}
	if m.core == coreDown {
		msg := "herdr-core is not reachable"
		if m.coreErr != nil {
			msg = firstLine(m.coreErr.Error())
		}
		band(stErrBand, "CORE UNAVAILABLE", msg+" · showing jobs from files")
	}
	if m.filesErr != nil {
		band(stErrBand, "FILES", firstLine(m.filesErr.Error()))
	}
	if m.files.Store != nil {
		if p := m.files.Store.Problems; len(p) > 0 {
			band(stWarnBand, "TICKETS", fmt.Sprintf("%d file%s skipped: %s: %s", len(p), plural(len(p)), m.rel(p[0].Path), firstLine(p[0].Err.Error())))
		}
	}
	if m.files.Err != nil {
		band(stWarnBand, "LOG", firstLine(m.files.Err.Error()))
	}
	return out
}

// footerHints are the footer's key hints: the open form's, the job view's, the help overlay's,
// the inbox view's or the board's.
func (m *Model) footerHints() []string {
	if keys := m.modalKeys(); keys != "" {
		return strings.Split(keys, " · ")
	}
	if m.goPending {
		return goHints
	}
	if m.viewing != 0 {
		return m.viewHints()
	}
	if m.helpOpen {
		return []string{"esc close", "q quit"}
	}
	if m.goalsOpen {
		return slices.Concat(m.goalHints(m.selectedGoal()), goalsNavHints)
	}
	if m.inboxOpen {
		return inboxHints(m.mouseHint())
	}
	// The selected job's actions, then a few keys to get around; ? lists the rest.
	return slices.Concat(m.actionHints(), m.navHints())
}

// footerGroups are the footer's hints in the groups it separates with a │: on the board the
// selected job's actions, then navHints; elsewhere one group.
func (m *Model) footerGroups() [][]string {
	hints := m.footerHints()
	if m.modalKeys() != "" || m.goPending || m.viewing != 0 || m.helpOpen || m.inboxOpen {
		return [][]string{hints}
	}
	n := len(m.actionHints())
	if m.goalsOpen {
		n = len(m.goalHints(m.selectedGoal()))
	}
	if n == 0 {
		return [][]string{hints}
	}
	return [][]string{hints[:n], hints[n:]}
}

// The footer separates hints with hintSep, and groups with groupSep; their widths in cells.
const (
	hintSep   = " · "
	groupSep  = "  │  "
	hintSepW  = 3
	groupSepW = 5
)

// footer renders the key hints centred on row y, recording each clickable hint's hit.
func (m *Model) footer(w, y int) string {
	var b strings.Builder
	type placed struct {
		x int
		h string
	}
	var hints []placed
	x := 0
	for gi, g := range m.footerGroups() {
		if gi > 0 {
			b.WriteString(stDim.Render(groupSep))
			x += groupSepW
		}
		for i, h := range g {
			if i > 0 {
				b.WriteString(stDim.Render(hintSep))
				x += hintSepW
			}
			hints = append(hints, placed{x: x, h: h})
			b.WriteString(m.styleHint(h))
			x += ansi.StringWidth(h)
		}
	}
	x0 := max((w-x)/2, 0)
	for _, p := range hints {
		if k, ok := hintKey(p.h); ok && x0+p.x < w {
			m.addHit(x0+p.x, y, min(x0+p.x+ansi.StringWidth(p.h), w), y+1, target{kind: hitHint, key: k})
		}
	}
	return fit(strings.Repeat(" ", x0)+b.String(), w)
}

// styleHint renders a footer hint: its key in the accent, what it does muted. On a read-only
// board a hint whose key it refuses is struck through.
func (m *Model) styleHint(h string) string {
	if k, ok := hintKey(h); m.opts.ReadOnly && m.mode == modeBoard && ok && isActionKey(k) && mutates(k) {
		return stStruck.Render(h)
	}
	k, what := helpHint(h)
	if what == "" {
		return stKey.Render(k)
	}
	return stKey.Render(k) + stDim.Render(" "+what)
}

// count is how many cards are in status s.
func (m *Model) count(s ticket.Status) int {
	n := 0
	for _, f := range m.cards() {
		if f.Status == s {
			n++
		}
	}
	return n
}

// lane is one column of the board as drawn: a status column with cards, or a strip of the
// consecutive columns that show none (empty or collapsed), headed by each one's name and count.
type lane struct {
	first int      // the index in columns() of its first column
	cols  []column // the column with cards, or the strip's columns
	strip bool
}

// lanes groups cols for drawing: each column with cards is a lane, and each run of cardless ones
// is one strip.
func lanes(cols []column) []lane {
	var out []lane
	for i, c := range cols {
		switch n := len(out); {
		case !c.cardless():
			out = append(out, lane{first: i, cols: []column{c}})
		case n > 0 && out[n-1].strip:
			out[n-1].cols = append(out[n-1].cols, c)
		default:
			out = append(out, lane{first: i, cols: []column{c}, strip: true})
		}
	}
	return out
}

// board renders the lanes side by side in h lines starting at row y0, recording their hits.
func (m *Model) board(w, h, y0 int) []string {
	ls := lanes(m.columns())
	sep := stDim.Render("│")
	widths := m.laneWidths(ls, w)
	rendered := make([][]string, len(ls))
	wide := false
	x0 := 0
	for i, l := range ls {
		var hits [][]hit
		cw := widths[i]
		if l.strip {
			rendered[i], hits = m.stripLines(l, cw)
		} else {
			wide = true
			c := l.cols[0]
			rendered[i], hits = m.columnLines(c, cw, h)
			m.addHit(x0, y0, x0+cw, y0+h, target{kind: hitColumn, col: l.first, status: c.status})
		}
		m.addLineHits(hits, x0, y0, cw)
		x0 += cw + 1
	}
	if !wide && len(ls) == 1 {
		// Nothing to show: say why under the strip.
		rendered[0] = append(rendered[0], "", stDim.Render(m.emptyText()))
	}
	out := make([]string, h)
	for row := range h {
		var b strings.Builder
		for i := range ls {
			if i > 0 {
				b.WriteString(sep)
			}
			line := ""
			if row < len(rendered[i]) {
				line = rendered[i][row]
			}
			b.WriteString(fit(line, widths[i]))
		}
		out[row] = b.String()
	}
	return out
}

// minColumn is the narrowest a column with cards gets before the board gives up sharing;
// roomyColumn the narrowest it gets before the strips wrap their headings to give it room.
const (
	minColumn   = 12
	roomyColumn = 40
)

// laneWidths shares w (less the separators) among ls: a strip takes its heading's width, on one
// line while the columns with cards keep roomyColumn each, else wrapped into at most a fifth of
// the board (or its widest item), and the columns with cards share the rest equally. A board of
// only one strip gives it all of w. Leftover cells go to the first columns.
func (m *Model) laneWidths(ls []lane, w int) []int {
	widths := make([]int, len(ls))
	var wide []int
	share := func(wrap bool) int {
		room := w - (len(ls) - 1)
		wide = wide[:0]
		for i, l := range ls {
			if !l.strip {
				wide = append(wide, i)
				continue
			}
			one, item := m.stripWidth(l)
			widths[i] = one
			if wrap {
				widths[i] = min(one, max(item, w/5))
			}
			room -= widths[i]
		}
		return room
	}
	room := share(false)
	if len(wide) > 0 && room < len(wide)*roomyColumn {
		room = share(true)
	}
	switch {
	case len(wide) == 0 && len(ls) == 1:
		widths[0] = w
		return widths
	case len(wide) == 0 || room < len(wide)*minColumn:
		// Nothing to give room to, or too little room: equal lanes.
		cw := (w - (len(ls) - 1)) / len(ls)
		for i := range widths {
			widths[i] = cw
		}
		return widths
	}
	for k, i := range wide {
		widths[i] = room / len(wide)
		if k < room%len(wide) {
			widths[i]++
		}
	}
	return widths
}

// stripItems are a strip's headings, one per column: "grading 0", and a collapsed column's
// "done 3 (d)".
func (m *Model) stripItems(l lane) []string {
	out := make([]string, len(l.cols))
	for i, c := range l.cols {
		out[i] = stColHead.Render(strings.ToLower(c.title())) + stDim.Render(fmt.Sprintf(" %d", c.size()))
		if c.collapsed {
			out[i] += stDim.Render(" (d)")
		}
	}
	return out
}

// stripSep separates a strip's items on one line; sepW is its width in cells.
const (
	stripSep = " · "
	sepW     = 3
)

// stripWidth is how wide the strip's heading is on one line, and its widest item.
func (m *Model) stripWidth(l lane) (one, item int) {
	items := m.stripItems(l)
	for i, s := range items {
		iw := ansi.StringWidth(s)
		item = max(item, iw)
		one += iw
		if i > 0 {
			one += sepW
		}
	}
	return one, item
}

// stripLines lays out the strip's items in w cells, wrapping onto more lines as needed, each
// item a hit that acts as its column's heading.
func (m *Model) stripLines(l lane, w int) ([]string, [][]hit) {
	var lines []string
	var hits [][]hit
	var cur string
	var curHits []hit
	x := 0
	for i, s := range m.stripItems(l) {
		iw := ansi.StringWidth(s)
		if x > 0 && x+sepW+iw > w {
			lines, hits = append(lines, cur), append(hits, curHits)
			cur, curHits, x = "", nil, 0
		}
		if x > 0 {
			cur += stDim.Render(stripSep)
			x += sepW
		}
		curHits = append(curHits, hit{x0: x, x1: x + iw, t: target{kind: hitHeader, status: l.cols[i].status}})
		cur += s
		x += iw
	}
	return append(lines, cur), append(hits, curHits)
}

// block is a run of lines that scrolls as one; sel marks the cursor's. hits, if set, are what
// each line holds where (see hit), x relative to the line.
type block struct {
	lines []string
	sel   bool
	hits  [][]hit
}

// columnHead is a column's heading: its title, its card count and how many of them are held.
func (m *Model) columnHead(c column) string {
	head := stColHead.Render(c.title()) + stDim.Render(fmt.Sprintf(" %d", c.size()))
	if n := m.heldCount(c); n > 0 {
		head += stHeld.Render(fmt.Sprintf(" (%d held)", n))
	}
	return head
}

// columnLines renders a column in at most h lines, with each line's hits.
func (m *Model) columnLines(c column, w, h int) ([]string, [][]hit) {
	head := m.columnHead(c)
	headHits := []hit{{x0: 0, x1: w, t: target{kind: hitHeader, status: c.status}}}
	var blocks []block
	for _, f := range c.cards {
		lines, hits := m.jobCardHits(f, w)
		blocks = append(blocks, block{lines: append(lines, ""), sel: cardID(f) == m.sel, hits: hits})
	}
	lines, hits := scrollHits(blocks, h-1)
	return append([]string{head}, lines...), append([][]hit{headHits}, hits...)
}

// inboxHints are the footer's keys in the inbox view.
func inboxHints(mouse string) []string {
	return []string{"↑↓ select", "enter open", "/ filter", "esc back", mouse, "q quit"}
}

// inboxView renders the inbox view in h lines from row y0: a heading, then a card per open
// concern that passes the filter. It records the cards' hits.
func (m *Model) inboxView(w, h, y0 int) []string {
	cs := m.shownConcerns()
	head := stColHead.Render("INBOX") + stDim.Render(fmt.Sprintf(" %d open concern%s", len(cs), plural(len(cs))))
	if len(cs) == 0 {
		text := "  no open concerns"
		if m.filter.Value() != "" {
			text = "  no concern matches the filter (esc clears it)"
		}
		return []string{head, "", stDim.Render(text)}
	}
	var blocks []block
	for _, t := range cs {
		card := []hit{{x0: 0, x1: w, t: target{kind: hitCard, id: t.ID}}}
		blocks = append(blocks, block{lines: append(m.concernCard(t, w), ""), sel: t.ID == m.sel, hits: [][]hit{card, card}})
	}
	m.addHit(0, y0+1, w, y0+h, target{kind: hitColumn, col: -1})
	lines, hits := scrollHits(blocks, h-1)
	m.addLineHits(hits, 0, y0+1, w)
	return append([]string{head}, lines...)
}

// concernCard renders an open concern for the inbox view: its title and who raised it.
func (m *Model) concernCard(t *ticket.Ticket, w int) []string {
	mark := " "
	title := fmt.Sprintf("%s %s", t.ID, t.Title)
	if t.ID == m.sel {
		mark = stCursor.Render("▌")
		title = stCursor.Render(title)
	}
	return []string{mark + fit(title, w-1), mark + fit(stDim.Render(m.raisedBy(t)), w-1)}
}

// raisedBy names who raised a concern: "from" the job (and ticket), with the job's title
// when it is known.
func (m *Model) raisedBy(t *ticket.Ticket) string {
	if t.RaisedBy == "" {
		return "from a person"
	}
	s := "from " + t.RaisedBy
	serial, _, _ := strings.Cut(t.RaisedBy, "/")
	if n, err := job.ParseSerial(serial); err == nil {
		if f := m.files.Jobs[n]; f != nil {
			s += " " + f.Title()
		}
	}
	return s
}

// active reports whether a job in status s should have an agent running.
func active(s ticket.Status) bool {
	return s == ticket.InProgress || s == ticket.NeedsInput || s == ticket.Grading || s == ticket.Review
}

func phase(s hc.LiveState) string {
	st, ok := phaseStyles[s.Phase]
	if !ok {
		return s.String()
	}
	return st.Render(s.String())
}

// stacked renders the narrow layout in h lines from row y0: one section per status, its cards
// as on the board.
func (m *Model) stacked(w, h, y0 int) []string {
	var blocks []block
	line := func(t target) [][]hit { return [][]hit{{{x0: 0, x1: w, t: t}}} }
	for _, c := range m.columns() {
		if c.size() == 0 {
			continue
		}
		head := m.columnHead(c)
		headHit := line(target{kind: hitHeader, status: c.status})
		if c.collapsed {
			blocks = append(blocks, block{lines: []string{head + stDim.Render("  (d to show)")}, hits: headHit})
			continue
		}
		blocks = append(blocks, block{lines: []string{head}, hits: headHit})
		for _, f := range c.cards {
			lines, hits := m.jobCardHits(f, w)
			blocks = append(blocks, block{lines: lines, sel: cardID(f) == m.sel, hits: hits})
		}
	}
	if n := len(m.openConcerns()); n > 0 {
		blocks = append(blocks, block{lines: []string{stColHead.Render("INBOX") + stDim.Render(fmt.Sprintf(" %d  (i to open)", n))},
			hits: line(target{kind: hitInbox})})
	}
	if len(blocks) == 0 {
		return []string{"", stDim.Render(m.emptyText())}
	}
	m.addHit(0, y0, w, y0+h, target{kind: hitColumn, col: -1})
	lines, hits := scrollHits(blocks, h)
	m.addLineHits(hits, 0, y0, w)
	return lines
}

// sectionHead is an attention list section's heading: its title as a pill, its card count and
// how many of them are held.
func (m *Model) sectionHead(s group) string {
	head := stPill.Render(" "+s.title+" ") + stDim.Render(fmt.Sprintf(" %d", len(s.goals)+len(s.cards)))
	if n := m.heldCount(column{cards: s.cards}); n > 0 {
		head += stHeld.Render(fmt.Sprintf(" (%d held)", n))
	}
	return head
}

// listMargin is the attention list's left margin: a space, then the column of the section rails.
const listMargin = 2

// rail is the mark a section's rows start with, in the section's rail style.
const rail = "┃"

// attention renders the attention list, the board's default view, w cells wide in h lines from
// row y0: the sections in order, each a heading and its cards a blank line apart, with the inbox
// line under Needs you and Done collapsed to its heading until d. It has a listMargin on the left.
// On a board at least NarrowWidth wide, where the detail pane sits beside the list, the margin's
// second column holds each section's rail, from its heading to its last line; the narrow layout
// has none.
func (m *Model) attention(fullW, h, y0 int) []string {
	w := fullW - listMargin
	rails := m.width >= NarrowWidth
	var blocks []block
	line := func(t target) [][]hit { return [][]hit{{{x0: 0, x1: w, t: t}}} }
	for i, s := range m.sections() {
		if last := len(blocks) - 1; i > 0 && !blocks[last].endsBlank() {
			blocks = append(blocks, block{lines: []string{""}})
		}
		first := len(blocks)
		blocks = append(blocks, m.sectionBlocks(s, i, w, line)...)
		if rails {
			railBlocks(blocks[first:], s.rail.Render(rail))
		}
	}
	if len(blocks) == 0 {
		return []string{"", stDim.Render(m.emptyText())}
	}
	m.addHit(0, y0, fullW, y0+h, target{kind: hitColumn, col: -1})
	lines, hits := scrollHits(blocks, h)
	m.addLineHits(hits, listMargin, y0, w)
	for i, l := range lines {
		if strings.HasPrefix(ansi.Strip(l), rail) {
			lines[i] = strings.Repeat(" ", listMargin-1) + l
		} else {
			lines[i] = strings.Repeat(" ", listMargin) + l
		}
	}
	return lines
}

// railBlocks puts mark, a section's rail, at the start of every line of its blocks but a blank
// last one, the line that separates it from the next section.
func railBlocks(blocks []block, mark string) {
	for bi := range blocks {
		b := &blocks[bi]
		b.lines = slices.Clone(b.lines)
		for li := range b.lines {
			if bi == len(blocks)-1 && li == len(b.lines)-1 && b.lines[li] == "" {
				continue
			}
			b.lines[li] = mark + b.lines[li]
		}
	}
}

// sectionBlocks are the blocks of the attention list's i-th section s, w cells wide: its heading,
// a block per card ending in a blank line, and the inbox line under Needs you.
func (m *Model) sectionBlocks(s group, i, w int, line func(target) [][]hit) []block {
	var blocks []block
	head := m.sectionHead(s)
	var headHit [][]hit
	if s.done {
		headHit = line(target{kind: hitHeader, status: ticket.Done})
	}
	if s.collapsed {
		return []block{{lines: []string{head + stDim.Render("  (d to show)")}, hits: headHit}}
	}
	blocks = append(blocks, block{lines: []string{head}, hits: headHit})
	for _, g := range s.goals {
		blocks = append(blocks, m.goalCalloutBlock(g, w))
	}
	for _, f := range s.cards {
		lines, hits := m.jobCardHits(f, w)
		blocks = append(blocks, block{lines: append(lines, ""), sel: cardID(f) == m.sel, hits: hits})
	}
	if i == 0 && s.title == "Needs you" {
		if n := len(m.openConcerns()); n > 0 {
			blocks = append(blocks, block{lines: []string{stBlocker.Render(fmt.Sprintf(" Inbox %d", n)) + stDim.Render("  (i to open)")},
				hits: line(target{kind: hitInbox})})
		}
	}
	return blocks
}

// endsBlank reports whether the block's last line is blank.
func (b block) endsBlank() bool { return len(b.lines) > 0 && b.lines[len(b.lines)-1] == "" }

func (m *Model) emptyText() string {
	if m.filter.Value() != "" {
		return "  nothing matches the filter (esc clears it)"
	}
	if !m.loaded {
		return "  loading jobs…"
	}
	return "  no jobs yet: plan one with the planner (rotor init opens its tab)"
}

// scroll flattens blocks into at most h lines, keeping the selected block in view and marking cut
// content with "↑ n" / "↓ n" lines.
func scroll(blocks []block, h int) []string {
	lines, _ := scrollHits(blocks, h)
	return lines
}

// scrollHits is scroll, also returning each kept line's hits (nil on the "more" lines).
func scrollHits(blocks []block, h int) ([]string, [][]hit) {
	if h <= 0 {
		return nil, nil
	}
	var lines []string
	var hits [][]hit
	selStart, selEnd := -1, -1
	for _, b := range blocks {
		if b.sel {
			selStart = len(lines)
			selEnd = len(lines) + len(b.lines)
		}
		lines = append(lines, b.lines...)
		for i := range b.lines {
			var lh []hit
			if i < len(b.hits) {
				lh = b.hits[i]
			}
			hits = append(hits, lh)
		}
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines, hits = lines[:len(lines)-1], hits[:len(hits)-1]
	}
	if len(lines) <= h {
		return lines, hits
	}
	start := 0
	if selStart >= 0 && selEnd > h-1 {
		start = max(min(selStart, selEnd-(h-2)), 0)
	}
	var out []string
	var outHits [][]hit
	if start > 0 {
		out = append(out, stDim.Render(fmt.Sprintf("↑ %d more", start)))
		outHits = append(outHits, nil)
		h--
	}
	end := min(start+h, len(lines))
	if end < len(lines) {
		end--
	}
	out = append(out, lines[start:end]...)
	outHits = append(outHits, hits[start:end]...)
	if end < len(lines) {
		out = append(out, stDim.Render(fmt.Sprintf("↓ %d more", len(lines)-end)))
		outHits = append(outHits, nil)
	}
	return out, outHits
}

// screenShown reports whether the detail pane shows the selected worker's screen: s is on and
// the job has a worker.
func (m *Model) screenShown() (hc.Terminal, bool) {
	if !m.showScreen {
		return hc.Terminal{}, false
	}
	return m.selectedWorker()
}

// narrowScreen is how many screen lines the narrow detail pane shows under the body.
const narrowScreen = 5

// minList is the narrowest the attention list gets beside the detail pane: room for a card with a
// 40-character title, its serial and a kind.
const minList = 60

// paneGap is the columns between the attention list and the detail pane beside it: the
// divider and a space.
const paneGap = 2

// listWidth is how wide the attention list is beside the detail pane in a board w cells wide:
// two fifths of it, at least minList, leaving the pane at least half.
func listWidth(w int) int {
	return min(max(w*2/5, minList), w/2)
}

// detailHeight is how tall the detail pane is with rest lines below the board's top: as tall as
// its body (and the screen, when shown), at least 7 lines, at most half of rest (three fifths
// expanded) and 18 lines (36 expanded).
func (m *Model) detailHeight(w, rest int) int {
	bw := w
	_, screen := m.screenShown()
	if screen && w >= NarrowWidth {
		bw = w * 11 / 20
	}
	body, _ := m.detailLines(m.selectedJob(), bw)
	want := len(body) + 1
	if screen {
		scr := len(m.screenLines())
		if w >= NarrowWidth {
			want = max(want, 3+scr)
		} else {
			want += 2 + min(scr, narrowScreen)
		}
	}
	if m.expanded {
		return min(max(want, 7), max(rest*3/5, 7), 36)
	}
	return min(max(want, 7), max(rest/2, 7), 18)
}

// detail renders the selected job's pane w cells wide in exactly h lines from row y0, column x0:
// its title rule, then its body, with the worker's screen in a titled border when s shows it.
// Under the board the screen sits beside the body (narrow, under it); on the side (right of the
// attention list) it sits under the body at the pane's width. It records the body's hits.
func (m *Model) detail(x0, w, h, y0 int, side bool) []string {
	f := m.selectedJob()
	head := m.detailTitle(f, w)
	body := h - 1
	lines := make([]string, body)
	term, screen := m.screenShown()
	key := m.detailKey()
	if !screen {
		info, hits := m.detailLines(f, w)
		m.addRegion(regionDetail, textRegion{x0: x0, y0: y0 + 1, w: w, h: min(len(info), body), lines: info, key: key})
		info = m.highlight(regionDetail, key, info)
		for i := range lines {
			lines[i] = fit("", w)
			if i < len(info) {
				lines[i] = fit(info[i], w)
			}
		}
		m.addLineHits(hits[:min(len(hits), body)], x0, y0+1, w)
		return append([]string{head}, lines...)
	}
	title := "screen · " + term.Address
	if side || w < NarrowWidth {
		// The body, then the screen's last lines in a box under it: on the side as many as
		// there are, narrow only a few.
		scr := m.screenLines()
		if !side {
			scr = scr[max(len(scr)-narrowScreen, 0):]
		}
		info, hits := m.detailLines(f, w)
		boxH := len(scr) + 2
		if side {
			boxH = min(boxH, max(body-len(info), narrowScreen+2))
		}
		keep := max(body-boxH, 0)
		info, hits = info[:min(len(info), keep)], hits[:min(len(hits), keep)]
		m.addRegion(regionDetail, textRegion{x0: x0, y0: y0 + 1, w: w, h: len(info), lines: info, key: key})
		box := screenBox(title, scr, w, min(boxH, body))
		all := append(m.highlight(regionDetail, key, info), box...)
		for i := range lines {
			lines[i] = fit("", w)
			if i < len(all) {
				lines[i] = fit(all[i], w)
			}
		}
		m.addLineHits(hits, x0, y0+1, w)
		return append([]string{head}, lines...)
	}
	lw := w * 11 / 20
	rw := w - lw - 1
	info, hits := m.detailLines(f, lw)
	m.addRegion(regionDetail, textRegion{x0: x0, y0: y0 + 1, w: lw, h: min(len(info), body), lines: info, key: key})
	info = m.highlight(regionDetail, key, info)
	box := screenBox(title, m.screenLines(), rw, body)
	for i := range lines {
		l := ""
		if i < len(info) {
			l = info[i]
		}
		lines[i] = fit(l, lw) + " " + box[i]
	}
	m.addLineHits(hits[:min(len(hits), body)], x0, y0+1, lw)
	return append([]string{head}, lines...)
}

// screenBox draws scr in a rounded border w cells wide and h lines tall, titled, in the border
// slot: its last lines when they don't all fit.
func screenBox(title string, scr []string, w, h int) []string {
	if h <= 0 || w < 4 {
		return make([]string, max(h, 0))
	}
	t := ansi.Truncate(" "+title+" ", w-3, "… ")
	top := stBorder.Render("╭─") + stDim.Render(t) + stBorder.Render(strings.Repeat("─", max(w-3-ansi.StringWidth(t), 0))+"╮")
	out := []string{top}
	inner := h - 2
	scr = scr[max(len(scr)-inner, 0):]
	for i := range max(inner, 0) {
		l := ""
		if i < len(scr) {
			l = scr[i]
		}
		out = append(out, stBorder.Render("│")+fit(l, w-2)+stBorder.Render("│"))
	}
	if h >= 2 {
		out = append(out, stBorder.Render("╰"+strings.Repeat("─", w-2)+"╯"))
	}
	return out
}

// eventEntry is one line of a job's or ticket's event list: the event, and the tickets it is
// about ("job" for the job itself, "02", "01–03").
type eventEntry struct {
	ev      events.Event
	tickets string
}

// eventEntries are id's events, newest first. For a job they include its tickets' events, and
// when named is set consecutive tickets with the same transition, actor and detail within a
// minute (a job readied with its tickets) are one entry naming the range.
func (m *Model) eventEntries(id ticket.ID, named bool) []eventEntry {
	evs := action.Log(m.files.Events, id)
	var out []eventEntry
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		nums := []int{}
		if eid, err := ticket.ParseID(e.Ticket); named && err == nil {
			nums = append(nums, eid.Number)
			for i > 0 && sameEvent(evs[i-1], e) {
				prev, err := ticket.ParseID(evs[i-1].Ticket)
				if err != nil {
					break
				}
				i--
				nums = append(nums, prev.Number)
			}
		}
		out = append(out, eventEntry{ev: e, tickets: ticketRange(nums)})
	}
	return out
}

// eventLines renders id's last n events, newest first, under an "events" heading (none when it has
// none). For a job they include its tickets' events, and show which one each is about when
// named is set.
func (m *Model) eventLines(id ticket.ID, n int, named bool) []string {
	entries := m.eventEntries(id, named)
	if len(entries) == 0 {
		return nil
	}
	out := []string{stBold.Render("events")}
	for _, en := range entries[:min(n, len(entries))] {
		e := en.ev
		line := fmt.Sprintf("  %s ago  ", age(m.now.Sub(e.TS)))
		if named {
			line += stJob.Render(fmt.Sprintf("%-7s", en.tickets)) + " "
		}
		line += fmt.Sprintf("%s→%s", orDash(e.From), orDash(e.To))
		if e.Actor != "" {
			line += " " + stDim.Render(e.Actor)
		}
		if e.Detail != "" {
			line += stDim.Render(": " + firstLine(e.Detail))
		}
		out = append(out, line)
	}
	return out
}

// sameEvent reports whether a and b are the same change to different tickets, close together.
func sameEvent(a, b events.Event) bool {
	d := a.TS.Sub(b.TS)
	return a.Ticket != b.Ticket && a.From == b.From && a.To == b.To && a.Actor == b.Actor && a.Detail == b.Detail &&
		d <= time.Minute && d >= -time.Minute
}

// ticketRange names tickets by number: "job" for none, "02", "01–03" for a run, else
// "01,03,04".
func ticketRange(nums []int) string {
	if len(nums) == 0 {
		return "job"
	}
	slices.Sort(nums)
	nums = slices.Compact(nums)
	if len(nums) == 1 {
		return fmt.Sprintf("%02d", nums[0])
	}
	if nums[len(nums)-1]-nums[0] == len(nums)-1 {
		return fmt.Sprintf("%02d–%02d", nums[0], nums[len(nums)-1])
	}
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = fmt.Sprintf("%02d", n)
	}
	return strings.Join(parts, ",")
}

// screenLines is the selected worker's last screen lines, or why there are none.
func (m *Model) screenLines() []string {
	term, ok := m.selectedWorker()
	switch {
	case m.core != coreUp:
		return []string{stDim.Render("core unavailable")}
	case !ok:
		return []string{stDim.Render("no worker terminal")}
	}
	s, ok := m.screens[term.Address]
	switch {
	case !ok:
		return []string{stDim.Render("reading…")}
	case s.err != nil:
		return []string{stErrText.Render(firstLine(s.err.Error()))}
	}
	lines := strings.Split(strings.TrimRight(ansi.Strip(strings.ReplaceAll(s.text, "\r", "")), "\n "), "\n")
	if len(lines) > screenLines {
		lines = lines[len(lines)-screenLines:]
	}
	for i, l := range lines {
		lines[i] = strings.TrimRight(clean(l), " ")
	}
	return lines
}

// clean drops control characters a screen read might still carry.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// section returns the text under the last "## heading" in body, up to the next heading.
func section(body []byte, heading string) string {
	var cur []string
	var found []string
	in := false
	sc := bufio.NewScanner(strings.NewReader(string(body)))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# ") {
			if in {
				found = cur
			}
			in = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == heading
			cur = nil
			continue
		}
		if in {
			cur = append(cur, line)
		}
	}
	if in {
		found = cur
	}
	return strings.TrimSpace(strings.Join(found, "\n"))
}

// summary is the ticket body's opening prose: what comes before its first "## " section, without
// the "# " title line.
func summary(body []byte) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(string(body)))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " ")
		if strings.HasPrefix(line, "## ") {
			break
		}
		if strings.HasPrefix(line, "# ") || line == "" && len(out) == 0 {
			continue
		}
		out = append(out, line)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func indent(text string, n int) []string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return lines
}

func (m *Model) rel(path string) string {
	if m.opts.Data != "" {
		if r, err := filepath.Rel(m.opts.Data, path); err == nil {
			return r
		}
	}
	return path
}

// fit truncates s to w cells and pads it to exactly w.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// age renders a duration the way the board shows time in state: 45s, 12m, 3h, 2d.
func age(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
