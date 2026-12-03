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
	v.WindowTitle = "rotor " + m.opts.Project
	return v
}

// Render returns the board as text, exactly m.height lines of at most m.width cells.
func (m *Model) Render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	w := m.width
	var top []string
	top = append(top, m.header(w))
	top = append(top, m.banners(w)...)
	if m.filtering || m.filter.Value() != "" {
		top = append(top, fit(m.filter.View(), w))
	}
	foot := append(m.escalationLine(w), m.reconLines(w)...)
	foot = append(foot, m.footer(w))

	rest := m.height - len(top) - len(foot)
	var detail []string
	if pane := m.modalPane(w, rest-1); pane != nil {
		detail = pane
		rest -= len(detail)
	} else if m.showDetail && (m.selected() != nil || m.selectedFeature() != nil) && rest >= 10 {
		dh := min(max(rest*2/5, 7), 18)
		detail = m.detail(w, dh)
		rest -= len(detail)
	}
	var board []string
	if rest > 0 {
		if w < NarrowWidth {
			board = m.stacked(w, rest)
		} else {
			board = m.board(w, rest)
		}
		for len(board) < rest {
			board = append(board, "")
		}
	}
	lines := append(top, board...)
	lines = append(lines, detail...)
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

func (m *Model) footer(w int) string {
	keys := m.modalKeys()
	if keys == "" {
		// The selected ticket's actions first: they matter most on a narrow screen.
		keys = strings.Join(slices.Concat(m.actionHints(),
			[]string{"←→↑↓ move", "enter detail", "/ filter", "b drafts", "d done", "q quit"}), " · ")
	}
	notice, st := m.notice, stDim
	switch {
	case m.mode == modeConfirm:
		notice, st = m.confirm.prompt, stWarnBand
	case m.noticeErr:
		st = stErrText
	}
	if notice == "" {
		return stDim.Render(fit(keys, w))
	}
	// The notice gets what the keys leave, but at least half the line.
	nw := max(w-ansi.StringWidth(keys)-3, w/2)
	return st.Render(fit(notice, nw)) + "   " + stDim.Render(fit(keys, w-nw-3))
}

// count is how many cards are in status s.
func (m *Model) count(s ticket.Status) int {
	n := 0
	for _, c := range m.cards() {
		if !c.concern && c.status() == s {
			n++
		}
	}
	return n
}

// board renders the columns side by side in h lines.
func (m *Model) board(w, h int) []string {
	cols := m.columns()
	sep := stDim.Render("│")
	cw := (w - (len(cols) - 1)) / len(cols)
	rendered := make([][]string, len(cols))
	for i, c := range cols {
		rendered[i] = m.columnLines(c, cw, h)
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
			b.WriteString(fit(line, cw))
		}
		out[row] = b.String()
	}
	return out
}

// block is a run of lines that scrolls as one; sel marks the cursor's.
type block struct {
	lines []string
	sel   bool
}

func (m *Model) columnLines(c column, w, h int) []string {
	head := stColHead.Render(c.title()) + stDim.Render(fmt.Sprintf(" %d", len(c.cards)))
	if c.collapsed {
		return []string{head, stDim.Render("(d to show)")}
	}
	if len(c.cards) == 0 {
		return []string{head, stDim.Render("·")}
	}
	var blocks []block
	for _, cd := range c.cards {
		var lines []string
		switch {
		case cd.feature != nil:
			lines = m.featureCard(cd.feature, w)
		case cd.concern:
			lines = m.concernCard(cd.ticket, w)
		default:
			lines = m.card(cd.ticket, w)
		}
		blocks = append(blocks, block{lines: append(lines, ""), sel: cd.id() == m.sel})
	}
	return append([]string{head}, scroll(blocks, h-1)...)
}

// card renders a ticket dispatched on its own for a column w cells wide.
func (m *Model) card(t *ticket.Ticket, w int) []string {
	mark := " "
	title := fmt.Sprintf("%s %s", t.ID, t.Title)
	if t.ID == m.sel {
		mark = stCursor.Render("▌")
		title = stCursor.Render(title)
	}
	lines := []string{mark + fit(title, w-1)}
	if s := m.status(t); s != "" {
		lines = append(lines, mark+fit(s, w-1))
	}
	if b := m.blockers(t); b != "" {
		lines = append(lines, mark+fit(stBlocker.Render("blocked by "+b), w-1))
	}
	return lines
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

// status is a ticket's one-line state: live agent state, time in status, attempts.
func (m *Model) status(t *ticket.Ticket) string {
	var parts []string
	if live := m.live(t); live != "" {
		parts = append(parts, live)
	}
	if since, ok := m.files.Since[t.ID]; ok {
		parts = append(parts, stDim.Render(age(m.now.Sub(since))))
	}
	if t.Attempts > 0 {
		parts = append(parts, stDim.Render(fmt.Sprintf("try %d", t.Attempts)))
	}
	return strings.Join(parts, stDim.Render(" · "))
}

// active reports whether a ticket in status s should have an agent running.
func active(s ticket.Status) bool {
	return s == ticket.InProgress || s == ticket.NeedsInput || s == ticket.Grading
}

// live renders the agent state shown on a card: the grader's while grading, else the worker's.
func (m *Model) live(t *ticket.Ticket) string {
	if t.Status == ticket.Grading {
		if g, ok := m.grader(t); ok {
			return "grader " + phase(g.LiveState())
		}
	}
	if term, ok := m.worker(t); ok {
		return phase(term.LiveState())
	}
	if active(t.Status) && m.core == coreUp {
		return stErrText.Render("no worker")
	}
	return ""
}

func phase(s hc.LiveState) string {
	st, ok := phaseStyles[s.Phase]
	if !ok {
		return s.String()
	}
	return st.Render(s.String())
}

// blockers lists t's blockers that aren't done.
func (m *Model) blockers(t *ticket.Ticket) string {
	var out []string
	for _, b := range t.BlockedBy {
		if bt := m.files.Store.Get(b); bt == nil || bt.Status != ticket.Done {
			out = append(out, m.ref(t, b))
		}
	}
	return strings.Join(out, " ")
}

// ref names ticket id as seen from t: its number within the same feature, else its full ID.
func (m *Model) ref(t *ticket.Ticket, id ticket.ID) string {
	if id.Feature == t.ID.Feature {
		return fmt.Sprintf("%02d", id.Number)
	}
	return id.String()
}

// chain renders t's unfinished blockers and, after "←", what blocks them in turn.
func (m *Model) chain(t *ticket.Ticket) []string {
	var out []string
	var walk func(cur *ticket.Ticket, prefix string, seen map[ticket.ID]bool)
	walk = func(cur *ticket.Ticket, prefix string, seen map[ticket.ID]bool) {
		for _, b := range cur.BlockedBy {
			bt := m.files.Store.Get(b)
			if bt != nil && bt.Status == ticket.Done {
				continue
			}
			state := "missing"
			if bt != nil {
				state = string(bt.Status)
			}
			line := prefix + m.ref(t, b) + " " + state
			if seen[b] {
				out = append(out, line+" (cycle)")
				continue
			}
			out = append(out, line)
			if bt != nil && len(out) < 8 {
				seen[b] = true
				walk(bt, prefix+"  ← ", seen)
				delete(seen, b)
			}
		}
	}
	walk(t, "", map[ticket.ID]bool{t.ID: true})
	return out
}

// stacked renders the narrow layout: one section per status, one line per card.
func (m *Model) stacked(w, h int) []string {
	var blocks []block
	for _, c := range m.columns() {
		if len(c.cards) == 0 {
			continue
		}
		head := stColHead.Render(c.title()) + stDim.Render(fmt.Sprintf(" %d", len(c.cards)))
		if c.collapsed {
			blocks = append(blocks, block{lines: []string{head + stDim.Render("  (d to show)")}})
			continue
		}
		blocks = append(blocks, block{lines: []string{head}})
		for _, cd := range c.cards {
			var line string
			switch {
			case cd.feature != nil:
				line = m.featureLine(cd.feature, w)
			case cd.concern:
				line = m.concernRow(cd.ticket, w)
			default:
				line = m.row(cd.ticket, w)
			}
			blocks = append(blocks, block{lines: []string{line}, sel: cd.id() == m.sel})
		}
	}
	if len(blocks) == 0 {
		return []string{"", stDim.Render(m.emptyText())}
	}
	return scroll(blocks, h)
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

// row renders a ticket dispatched on its own as one line of the narrow layout.
func (m *Model) row(t *ticket.Ticket, w int) string {
	mark := "  "
	title := fmt.Sprintf("%s %s", t.ID, t.Title)
	if t.ID == m.sel {
		mark = stCursor.Render("▌ ")
		title = stCursor.Render(title)
	}
	meta := m.status(t)
	if b := m.blockers(t); b != "" {
		if meta != "" {
			meta += stDim.Render(" · ")
		}
		meta += stBlocker.Render("blocked by " + b)
	}
	return line(mark, title, meta, w)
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
	if h <= 0 {
		return nil
	}
	var lines []string
	selStart, selEnd := -1, -1
	for _, b := range blocks {
		if b.sel {
			selStart = len(lines)
			selEnd = len(lines) + len(b.lines)
		}
		lines = append(lines, b.lines...)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= h {
		return lines
	}
	start := 0
	if selStart >= 0 && selEnd > h-1 {
		start = max(min(selStart, selEnd-(h-2)), 0)
	}
	var out []string
	if start > 0 {
		out = append(out, stDim.Render(fmt.Sprintf("↑ %d more", start)))
		h--
	}
	end := min(start+h, len(lines))
	if end < len(lines) {
		end--
	}
	out = append(out, lines[start:end]...)
	if end < len(lines) {
		out = append(out, stDim.Render(fmt.Sprintf("↓ %d more", len(lines)-end)))
	}
	return out
}

// detail renders the selected card's pane in exactly h lines.
func (m *Model) detail(w, h int) []string {
	var title string
	var facts, sections []string
	if f := m.selectedFeature(); f != nil {
		title = fmt.Sprintf("─ %s %s ", f.ID(), f.Title())
		facts, sections = m.featureInfo(f)
	} else {
		t := m.selected()
		title = fmt.Sprintf("─ %s %s ", t.ID, t.Title)
		facts, sections = m.info(t)
	}
	title = ansi.Truncate(title, w-1, "… ")
	head := stPaneTitle.Render(title) + stDim.Render(strings.Repeat("─", w-ansi.StringWidth(title)))
	body := h - 1
	info := slices.Concat(facts, sections)
	scr := m.screenLines()
	var lines []string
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

// info is the detail pane's text about t: the facts (status, worker, branch, blockers), then the
// sections (question and answer, verdict, events, the ticket's summary).
func (m *Model) info(t *ticket.Ticket) (facts, sections []string) {
	sep := stDim.Render(" · ")
	head := []string{stBold.Render(string(t.Status))}
	if since, ok := m.files.Since[t.ID]; ok {
		head = append(head, age(m.now.Sub(since)))
	}
	attempts := fmt.Sprintf("try %d", t.Attempts)
	if m.opts.MaxAttempts > 0 {
		attempts += fmt.Sprintf("/%d", m.opts.MaxAttempts)
	}
	head = append(head, attempts, stFeature.Render(t.FeatureSlug))
	out := []string{strings.Join(head, sep)}

	worker := "worker: none"
	if term, ok := m.worker(t); ok {
		worker = "worker " + term.Address
		if term.Name != "" {
			worker += " " + stDim.Render(term.Name)
		}
		worker += sep + phase(term.LiveState())
	} else if t.Worker != "" {
		worker = "worker " + t.Worker + sep + stDim.Render("not seen")
	}
	if g, ok := m.grader(t); ok {
		worker += sep + "grader " + g.Address + " " + phase(g.LiveState())
	}
	out = append(out, worker)

	var refs []string
	if t.Branch != "" {
		refs = append(refs, "branch "+t.Branch)
	}
	if t.PR != "" {
		refs = append(refs, "pr "+t.PR)
	}
	if len(refs) > 0 {
		out = append(out, strings.Join(refs, sep))
	}
	if chain := m.chain(t); len(chain) > 0 {
		out = append(out, stBlocker.Render("blocked by"))
		for _, c := range chain {
			out = append(out, "  "+stBlocker.Render(c))
		}
	}
	facts, out = out, nil
	for _, sec := range []string{"Question", "Answer"} {
		if text := section(t.Body, sec); text != "" {
			out = append(out, stBold.Render(strings.ToLower(sec)))
			out = append(out, indent(text, 3)...)
		}
	}
	if v, ok := m.files.Verdicts[t.ID]; ok {
		out = append(out, stBold.Render("verdict ")+v.Verdict+stDim.Render(fmt.Sprintf(" (%d/%d met)", v.Met(), len(v.Criteria))))
		for _, c := range v.Criteria {
			mark := phaseStyles[hc.PhaseIdle].Render("✓")
			if !c.Met {
				mark = stErrText.Render("✗")
			}
			out = append(out, "  "+mark+" "+firstLine(c.Text))
			if c.Evidence != "" {
				out = append(out, stDim.Render("    "+firstLine(c.Evidence)))
			}
		}
		if v.Feedback != "" {
			out = append(out, indent(v.Feedback, 2)...)
		}
	}
	out = append(out, m.eventLines(t.ID, 3, false)...)
	if text := summary(t.Body); len(text) > 0 {
		out = append(out, stBold.Render("ticket"))
		for _, l := range text {
			out = append(out, "  "+l)
		}
	}
	return facts, out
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
			who := "feature"
			if eid, err := ticket.ParseID(e.Ticket); err == nil {
				who = fmt.Sprintf("%02d", eid.Number)
			}
			line += stFeature.Render(fmt.Sprintf("%-7s", who)) + " "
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
