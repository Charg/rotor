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
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/ticket"
)

// NarrowWidth is the width below which the board stacks its columns into one list.
const NarrowWidth = 110

var (
	stBold      = lipgloss.NewStyle().Bold(true)
	stDim       = lipgloss.NewStyle().Faint(true)
	stColHead   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	stFeature   = lipgloss.NewStyle().Faint(true).Italic(true)
	stCursor    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("5"))
	stBlocker   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	stHeld      = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	stStruck    = lipgloss.NewStyle().Faint(true).Strikethrough(true)
	stErrText   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	stWarnBand  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(lipgloss.Color("3"))
	stErrBand   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("1"))
	stPaneTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))

	phaseStyles = map[hc.Phase]lipgloss.Style{
		hc.PhaseBooting: lipgloss.NewStyle().Faint(true),
		hc.PhaseWorking: lipgloss.NewStyle().Foreground(lipgloss.Color("4")),
		hc.PhaseIdle:    lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
		hc.PhaseBlocked: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3")),
		hc.PhaseError:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("1")),
		hc.PhaseExited:  lipgloss.NewStyle().Foreground(lipgloss.Color("1")),
		hc.PhaseUnknown: lipgloss.NewStyle().Foreground(lipgloss.Color("1")),
	}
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
	var top []string
	top = append(top, m.header(w))
	top = append(top, m.banners(w)...)
	if m.filtering || m.filter.Value() != "" {
		top = append(top, fit(m.filter.View(), w))
	}
	esc, mgmtX := m.escalationLine(w)
	foot := append(esc, m.reconLines(w)...)
	foot = append(foot, m.footer(w, m.height-1))

	rest := m.height - len(top) - len(foot)
	var detail []string
	if pane := m.modalPane(w, rest-1); pane != nil {
		detail = pane
		rest -= len(detail)
	} else if m.viewing == 0 && m.showDetail && m.selectedFeature() != nil && rest >= 10 {
		dh := min(max(rest*2/5, 7), 18)
		detail = m.detail(w, dh)
		rest -= len(detail)
	}
	var board []string
	if rest > 0 {
		switch {
		case m.viewing != 0:
			board = m.featureView(w, rest, len(top))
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

func (m *Model) header(w int) string {
	left := stBold.Render("rotor") + " " + m.opts.Project
	if m.opts.Version != "" {
		left += " " + stDim.Render(m.opts.Version)
	}
	if n := m.count(ticket.Draft); n > 0 && !m.showDrafts {
		left += stDim.Render(fmt.Sprintf("  %d draft%s (b)", n, plural(n)))
	}
	var right string
	switch m.core {
	case coreConnecting:
		right = stDim.Render("core: connecting")
	case coreUp:
		n := len(m.mirror.Terminals)
		right = phaseStyles[hc.PhaseIdle].Render("core: connected") + stDim.Render(fmt.Sprintf(" (%d terminal%s)", n, plural(n)))
	case coreDown:
		right = stErrText.Render("core: unavailable")
	}
	gap := w - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return fit(left, w)
	}
	return left + strings.Repeat(" ", gap) + right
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
	if m.core == coreDown {
		msg := "herdr-core is not reachable"
		if m.coreErr != nil {
			msg = firstLine(m.coreErr.Error())
		}
		band(stErrBand, "CORE UNAVAILABLE", msg+" · showing features from files")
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

// footerHints are the footer's key hints: the open form's, the feature view's or the board's.
func (m *Model) footerHints() []string {
	if keys := m.modalKeys(); keys != "" {
		return []string{keys}
	}
	if m.goPending {
		return goHints
	}
	if m.viewing != 0 {
		return m.viewHints()
	}
	// The selected ticket's actions first: they matter most on a narrow screen.
	return slices.Concat(m.actionHints(),
		[]string{"←→↑↓ move", "enter open", "tab detail", "/ filter", "b drafts", "d done", m.mouseHint()},
		m.boardHints(), []string{"g go to", "q quit"})
}

// footer renders the notice and key hints on row y, recording each clickable hint's hit.
func (m *Model) footer(w, y int) string {
	hints := m.footerHints()
	plain := strings.Join(hints, " · ")
	keys := m.styleHints(hints)
	notice, st := m.notice, stDim
	switch {
	case m.mode == modeConfirm:
		notice, st = m.confirm.prompt, stWarnBand
	case m.noticeErr:
		st = stErrText
	}
	if notice == "" {
		m.hintHits(hints, 0, w, y)
		return fit(keys, w)
	}
	// The notice gets what the keys leave, but at least half the line.
	nw := max(w-ansi.StringWidth(plain)-3, w/2)
	m.hintHits(hints, nw+3, w, y)
	return st.Render(fit(notice, nw)) + "   " + fit(keys, w-nw-3)
}

// styleHints renders the footer's hints dim, striking through on a read-only board the ones whose
// key it refuses.
func (m *Model) styleHints(hints []string) string {
	out := make([]string, len(hints))
	for i, h := range hints {
		k, ok := hintKey(h)
		if m.opts.ReadOnly && m.mode == modeBoard && ok && isActionKey(k) && mutates(k) {
			out[i] = stStruck.Render(h)
		} else {
			out[i] = stDim.Render(h)
		}
	}
	return strings.Join(out, stDim.Render(" · "))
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

// board renders the columns side by side in h lines starting at row y0, recording their hits.
func (m *Model) board(w, h, y0 int) []string {
	cols := m.columns()
	sep := stDim.Render("│")
	widths := m.columnWidths(cols, w)
	rendered := make([][]string, len(cols))
	x0 := 0
	for i, c := range cols {
		var hits [][]hit
		cw := widths[i]
		rendered[i], hits = m.columnLines(c, cw, h)
		m.addHit(x0, y0, x0+cw, y0+h, target{kind: hitColumn, col: i, status: c.status, inbox: c.inbox})
		m.addLineHits(hits, x0, y0, cw)
		x0 += cw + 1
	}
	out := make([]string, h)
	for row := range h {
		var b strings.Builder
		for i := range cols {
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

// minColumn is the narrowest an empty or collapsed column gets.
const minColumn = 12

// columnWidths shares w (less the separators) among cols: an empty or collapsed column takes just
// its heading's width, at least minColumn, and the columns with cards share the rest equally (all
// columns do, when none has cards). Leftover cells go to the first columns.
func (m *Model) columnWidths(cols []column, w int) []int {
	room := w - (len(cols) - 1)
	widths := make([]int, len(cols))
	var wide []int
	for i, c := range cols {
		if c.collapsed || c.size() == 0 {
			widths[i] = max(ansi.StringWidth(m.columnHead(c)), minColumn)
			room -= widths[i]
			continue
		}
		wide = append(wide, i)
	}
	if len(wide) == 0 || room < len(wide)*minColumn {
		// Nothing to give room to, or too little room: equal columns, as before.
		cw := (w - (len(cols) - 1)) / len(cols)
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
	headHits := []hit{{x0: 0, x1: w, t: target{kind: hitHeader, status: c.status, inbox: c.inbox}}}
	if c.collapsed {
		return []string{head, stDim.Render("(d to show)")}, [][]hit{headHits, headHits}
	}
	if c.size() == 0 {
		return []string{head, stDim.Render("·")}, [][]hit{headHits}
	}
	var blocks []block
	for _, f := range c.cards {
		lines, hits := m.featureCardHits(f, w)
		blocks = append(blocks, block{lines: append(lines, ""), sel: cardID(f) == m.sel, hits: hits})
	}
	for _, t := range c.concerns {
		lines := append(m.concernCard(t, w), "")
		card := []hit{{x0: 0, x1: w, t: target{kind: hitCard, id: t.ID}}}
		blocks = append(blocks, block{lines: lines, sel: t.ID == m.sel, hits: [][]hit{card, card}})
	}
	lines, hits := scrollHits(blocks, h-1)
	return append([]string{head}, lines...), append([][]hit{headHits}, hits...)
}

// concernCard renders an open concern for the inbox column: its title and who raised it.
func (m *Model) concernCard(t *ticket.Ticket, w int) []string {
	mark := " "
	title := fmt.Sprintf("%s %s", t.ID, t.Title)
	if t.ID == m.sel {
		mark = stCursor.Render("▌")
		title = stCursor.Render(title)
	}
	return []string{mark + fit(title, w-1), mark + fit(stDim.Render(m.raisedBy(t)), w-1)}
}

// concernRow renders an open concern as one line of the narrow layout.
func (m *Model) concernRow(t *ticket.Ticket, w int) string {
	mark := "  "
	title := fmt.Sprintf("%s %s", t.ID, t.Title)
	if t.ID == m.sel {
		mark = stCursor.Render("▌ ")
		title = stCursor.Render(title)
	}
	return line(mark, title, stDim.Render(m.raisedBy(t)), w)
}

// raisedBy names who raised a concern: "from" the feature (and ticket), with the feature's title
// when it is known.
func (m *Model) raisedBy(t *ticket.Ticket) string {
	if t.RaisedBy == "" {
		return "from a person"
	}
	s := "from " + t.RaisedBy
	serial, _, _ := strings.Cut(t.RaisedBy, "/")
	if n, err := feature.ParseSerial(serial); err == nil {
		if f := m.files.Features[n]; f != nil {
			s += " " + f.Title()
		}
	}
	return s
}

// active reports whether a feature in status s should have an agent running.
func active(s ticket.Status) bool {
	return s == ticket.InProgress || s == ticket.NeedsInput || s == ticket.Grading
}

func phase(s hc.LiveState) string {
	st, ok := phaseStyles[s.Phase]
	if !ok {
		return s.String()
	}
	return st.Render(s.String())
}

// stacked renders the narrow layout in h lines from row y0: one section per status, one line per
// card.
func (m *Model) stacked(w, h, y0 int) []string {
	var blocks []block
	line := func(t target) [][]hit { return [][]hit{{{x0: 0, x1: w, t: t}}} }
	for _, c := range m.columns() {
		if c.size() == 0 {
			continue
		}
		head := m.columnHead(c)
		headHit := line(target{kind: hitHeader, status: c.status, inbox: c.inbox})
		if c.collapsed {
			blocks = append(blocks, block{lines: []string{head + stDim.Render("  (d to show)")}, hits: headHit})
			continue
		}
		blocks = append(blocks, block{lines: []string{head}, hits: headHit})
		for _, f := range c.cards {
			blocks = append(blocks, block{lines: []string{m.featureLine(f, w)}, sel: cardID(f) == m.sel,
				hits: line(target{kind: hitCard, id: cardID(f)})})
		}
		for _, t := range c.concerns {
			blocks = append(blocks, block{lines: []string{m.concernRow(t, w)}, sel: t.ID == m.sel,
				hits: line(target{kind: hitCard, id: t.ID})})
		}
	}
	if len(blocks) == 0 {
		return []string{"", stDim.Render(m.emptyText())}
	}
	m.addHit(0, y0, w, y0+h, target{kind: hitColumn, col: -1})
	lines, hits := scrollHits(blocks, h)
	m.addLineHits(hits, 0, y0, w)
	return lines
}

func (m *Model) emptyText() string {
	if m.filter.Value() != "" {
		return "  nothing matches the filter (esc clears it)"
	}
	if !m.loaded {
		return "  loading features…"
	}
	return "  no tickets yet: plan a feature with mgmt (/to-spec, /to-tickets)"
}

// line lays out one row of the narrow layout: the marked title, then meta in at most half the room.
func line(mark, title, meta string, w int) string {
	room := w - 2
	mw := min(ansi.StringWidth(meta), room/2)
	meta = fit(meta, mw)
	return mark + fit(title, room-mw-1) + " " + meta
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

// detail renders the selected card's pane in exactly h lines.
func (m *Model) detail(w, h int) []string {
	f := m.selectedFeature()
	title := fmt.Sprintf("─ %s %s ", f.ID(), f.Title())
	facts, sections := m.featureInfo(f)
	title = ansi.Truncate(title, w-1, "… ")
	head := stPaneTitle.Render(title) + stDim.Render(strings.Repeat("─", w-ansi.StringWidth(title)))
	body := h - 1
	info := slices.Concat(facts, sections)
	var lines []string
	if _, ok := m.selectedWorker(); !ok {
		// No screen to show: the info takes the full width.
		for i := range body {
			l := ""
			if i < len(info) {
				l = info[i]
			}
			lines = append(lines, fit(l, w))
		}
		return append([]string{head}, lines...)
	}
	scr := m.screenLines()
	if w >= NarrowWidth {
		lw := w * 11 / 20
		rw := w - lw - 1
		right := append([]string{stDim.Render("screen")}, scr...)
		for i := range body {
			l, r := "", ""
			if i < len(info) {
				l = info[i]
			}
			if i < len(right) {
				r = right[i]
			}
			lines = append(lines, fit(l, lw)+stDim.Render("│")+fit(r, rw))
		}
	} else {
		// Narrow: the facts, then the last few screen lines, then the rest.
		lines = append(lines, facts...)
		if keep := min(len(scr), body-len(facts)-1, 5); keep > 0 {
			lines = append(lines, stDim.Render("screen"))
			lines = append(lines, scr[len(scr)-keep:]...)
		}
		lines = append(lines, sections...)
		for len(lines) < body {
			lines = append(lines, "")
		}
		lines = lines[:body]
	}
	return append([]string{head}, lines...)
}

// eventLines renders id's last n events, newest first, under an "events" heading (none when it has
// none). For a feature they include its tickets' events, and show which one each is about when
// named is set.
func (m *Model) eventLines(id ticket.ID, n int, named bool) []string {
	evs := action.Log(m.files.Events, id)
	if len(evs) == 0 {
		return nil
	}
	out := []string{stBold.Render("events")}
	for i := len(evs) - 1; i >= 0 && len(out) <= n; i-- {
		e := evs[i]
		line := fmt.Sprintf("  %s ago  ", age(m.now.Sub(e.TS)))
		if named {
			// Consecutive tickets with the same transition, actor and detail within a minute (a
			// feature readied with its tickets) are one line naming the range.
			nums := []int{}
			if eid, err := ticket.ParseID(e.Ticket); err == nil {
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
			line += stFeature.Render(fmt.Sprintf("%-7s", ticketRange(nums))) + " "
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

// ticketRange names tickets by number: "feature" for none, "02", "01–03" for a run, else
// "01,03,04".
func ticketRange(nums []int) string {
	if len(nums) == 0 {
		return "feature"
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
	if m.opts.Root != "" {
		if r, err := filepath.Rel(m.opts.Root, path); err == nil {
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
