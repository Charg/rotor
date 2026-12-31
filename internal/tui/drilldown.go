package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/ticket"
)

// The job view: enter on a card opens a full-screen view of its job, the spec and tickets
// listed on the left and the selected one shown on the right in a scrolling viewport. The board's
// selection (m.sel) is left alone, so esc returns to the same card.

// openView opens the job view on the selected card: a job at its spec, a concern at its
// ticket in the inbox.
func (m *Model) openView() {
	if f := m.selectedJob(); f != nil {
		m.openAt(f.Serial, 0)
		return
	}
	if c := m.selectedConcern(); c != nil {
		if in := m.inbox(); in != nil {
			m.openAt(in.Serial, slices.Index(in.Tickets, c)+1)
		}
	}
}

// openAt opens the job view on job serial at entry idx (0 the spec, i the i-th ticket).
func (m *Model) openAt(serial, idx int) {
	m.viewing, m.viewIdx = serial, max(idx, 0)
	m.vp.GotoTop()
}

// closeView returns to the board.
func (m *Model) closeView() {
	m.viewing, m.viewIdx = 0, 0
	m.clearSelection()
}

// viewJob is the job the view shows, or nil on the board.
func (m *Model) viewJob() *job.Job {
	if m.viewing == 0 {
		return nil
	}
	return m.files.Jobs[m.viewing]
}

// viewTicket is the ticket selected in the view, or nil when the spec is.
func (m *Model) viewTicket() *ticket.Ticket {
	f := m.viewJob()
	if f == nil || m.viewIdx < 1 || m.viewIdx > len(f.Tickets) {
		return nil
	}
	return f.Tickets[m.viewIdx-1]
}

// fixView keeps the view on a job that still exists after a reload, else returns to the board.
func (m *Model) fixView() {
	if m.viewing == 0 {
		return
	}
	f := m.viewJob()
	if f == nil {
		m.closeView()
		return
	}
	m.viewIdx = min(m.viewIdx, len(f.Tickets))
}

// moveView moves the view's cursor by d entries.
func (m *Model) moveView(d int) {
	f := m.viewJob()
	if f == nil {
		return
	}
	idx := min(max(m.viewIdx+d, 0), len(f.Tickets))
	if idx != m.viewIdx {
		m.viewIdx = idx
		m.vp.GotoTop()
	}
}

// viewKey handles a key in the job view. ok is false for keys it leaves to the board.
func (m *Model) viewKey(key string) (cmd tea.Cmd, ok bool) {
	switch key {
	case "esc":
		m.closeView()
	case "j", "down":
		m.moveView(1)
	case "k", "up":
		m.moveView(-1)
	case "home", "g":
		m.moveView(-m.viewIdx)
	case "end", "G":
		m.moveView(1 << 20)
	case "pgdown", "space":
		m.vp.PageDown()
	case "pgup":
		m.vp.PageUp()
	case "ctrl+d":
		m.vp.HalfPageDown()
	case "ctrl+u":
		m.vp.HalfPageUp()
	case "y":
		return m.copyEntry(), true
	case "r":
		// A draft ticket readies on its own; otherwise r readies the job.
		t := m.viewTicket()
		if t == nil || t.Status != ticket.Draft {
			return nil, false
		}
		if m.opts.ReadOnly {
			m.fail(fmt.Errorf("%s: read-only board (another board or rotor command holds %s)", key, lock.Board))
			return nil, true
		}
		data, id := m.opts.Data, t.ID
		return m.run("ready", func(context.Context) (string, error) {
			return transitionText(action.Ready(data, ticket.Human, id))
		}), true
	case "q", "ctrl+c", "tab", "a", "f", "l", "x", "P", "R", "m", "M", "o", "e":
		return nil, false
	default:
		// Board-only keys (filter, column moves, drafts, done) do nothing here.
		return nil, true
	}
	return nil, true
}

// viewHints are the footer's keys in the job view.
func (m *Model) viewHints() []string {
	var out []string
	if t := m.viewTicket(); t != nil && t.Status == ticket.Draft {
		out = append(out, "r ready "+fmt.Sprintf("%02d", t.ID.Number))
	}
	return slices.Concat(out, m.actionHints(), []string{"y copy", "↑↓ select", "pgup/pgdn scroll", "esc back", m.mouseHint(), "q quit"})
}

// jobView renders the open job in h lines from row y0: a title rule, then the entry list
// beside (or, narrow, above) the selected entry. It records the list rows' and viewport's hits.
func (m *Model) jobView(w, h, y0 int) []string {
	f := m.viewJob()
	if f == nil || h <= 0 {
		return nil
	}
	title := ansi.Truncate(fmt.Sprintf("─ %s · %s ", jobTitle(f), f.Status), w-1, "… ")
	out := []string{stPaneTitle.Render(title) + stDim.Render(strings.Repeat("─", max(w-ansi.StringWidth(title), 0)))}
	body := h - 1
	if body <= 0 {
		return out
	}
	if w >= NarrowWidth {
		lw := max(w/3, 24)
		rw := w - lw - 1
		left := m.viewList(f, lw, body, 0, y0+1)
		right := m.viewContent(f, rw, body, lw+1, y0+1)
		m.addHit(lw+1, y0+1, w, y0+1+body, target{kind: hitViewport})
		for i := range body {
			l, r := "", ""
			if i < len(left) {
				l = left[i]
			}
			if i < len(right) {
				r = right[i]
			}
			out = append(out, fit(l, lw)+stDim.Render("│")+fit(r, rw))
		}
		return out
	}
	// Narrow: the list on top, at most a third of the room, then the selected entry.
	lh := min(len(f.Tickets)+1, max(body/3, 2))
	out = append(out, m.viewList(f, w, lh, 0, y0+1)...)
	for len(out) < 1+lh {
		out = append(out, "")
	}
	out = append(out, stDim.Render(strings.Repeat("─", w)))
	if ch := body - lh - 1; ch > 0 {
		out = append(out, m.viewContent(f, w, ch, 0, y0+2+lh)...)
		m.addHit(0, y0+2+lh, w, y0+2+lh+ch, target{kind: hitViewport})
	}
	return out
}

// viewList is the view's left side: the spec, then each ticket with its status mark and verdict,
// in h lines at (x0, y0).
func (m *Model) viewList(f *job.Job, w, h, x0, y0 int) []string {
	row := func(idx int, text, meta string) block {
		mark := " "
		if idx == m.viewIdx {
			mark = stCursor.Render("▌")
			text = stCursor.Render(ansi.Strip(text))
		}
		room := w - 1
		if meta != "" {
			room -= ansi.StringWidth(meta) + 1
		}
		l := mark + fit(text, room)
		if meta != "" {
			l += " " + meta
		}
		return block{lines: []string{l}, sel: idx == m.viewIdx, hits: [][]hit{{{x0: 0, x1: w, t: target{kind: hitViewRow, idx: idx}}}}}
	}
	blocks := []block{row(0, "spec", "")}
	for i, t := range f.Tickets {
		meta := ""
		if v, ok := m.files.Verdicts[t.ID]; ok && len(v.Criteria) > 0 {
			st := stDim
			if v.Met() < len(v.Criteria) {
				st = stErrText
			}
			meta = st.Render(fmt.Sprintf("%d/%d", v.Met(), len(v.Criteria)))
		}
		blocks = append(blocks, row(i+1, checkItem(t), meta))
	}
	m.addHit(x0, y0, x0+w, y0+h, target{kind: hitViewList})
	lines, hits := scrollHits(blocks, h)
	m.addLineHits(hits, x0, y0, w)
	return lines
}

// viewContent is the selected entry, wrapped to w and scrolled by the viewport, in h lines drawn
// at (x0, y0). It records the viewport's text region and draws the selection in it.
func (m *Model) viewContent(f *job.Job, w, h, x0, y0 int) []string {
	var lines []string
	if t := m.viewTicket(); t != nil {
		lines = m.ticketLines(f, t, w)
	} else {
		lines = m.specLines(f, w)
	}
	m.vp.SetWidth(w)
	m.vp.SetHeight(h)
	key := m.viewEntryKey()
	m.vp.SetContentLines(m.highlight(regionView, key, lines))
	m.addRegion(regionView, textRegion{x0: x0, y0: y0, w: w, h: h, off: m.vp.YOffset(), lines: lines, key: key})
	out := strings.Split(m.vp.View(), "\n")
	if len(out) > h {
		out = out[:h]
	}
	return out
}

// specLines is the spec as the view shows it: the facts, a done spike's conclusion, report path
// and first lines, its question and answer, then its body.
func (m *Model) specLines(f *job.Job, w int) []string {
	facts := m.jobFacts(f)
	lines := slices.Clone(facts)
	if r, ok := m.state().Report(f); ok {
		if c := m.state().Conclusion(f); c != "" {
			lines = append(lines, "", stBold.Render("conclusion")+" "+c)
		}
		lines = append(lines, "", stBold.Render("report")+" "+r.Path+stDim.Render(" · e opens it"))
		for _, l := range r.Preview {
			lines = append(lines, stDim.Render("  "+l))
		}
	}
	if qa := m.qaLines(f.Body, w); len(qa) > 0 {
		lines = append(append(lines, ""), qa...)
	}
	lines = append(append(lines, ""), m.bodyLines(f.Body, w)...)
	return wrapLines(lines, w)
}

// ticketLines is a ticket as the view shows it: its status, touches and blockers, its acceptance
// criteria as graded, its question and answer, its last events, then its body.
func (m *Model) ticketLines(f *job.Job, t *ticket.Ticket, w int) []string {
	sep := stDim.Render(" · ")
	head := []string{stBold.Render(string(t.Status)), t.ID.String()}
	if since, ok := m.files.Since[t.ID]; ok {
		head = append(head, age(m.now.Sub(since)))
	}
	lines := []string{strings.Join(head, sep), stBold.Render(t.Title)}
	if len(t.Touches) > 0 {
		lines = append(lines, stDim.Render("touches ")+strings.Join(t.Touches, ", "))
	}
	if len(t.BlockedBy) > 0 {
		var ids []string
		for _, b := range t.BlockedBy {
			s := b.String()
			if b.Job == f.Serial {
				s = fmt.Sprintf("%02d", b.Number)
			}
			ids = append(ids, s)
		}
		lines = append(lines, stDim.Render("blocked by ")+strings.Join(ids, ", "))
	}
	if t.RaisedBy != "" || job.IsInbox(f) {
		lines = append(lines, stDim.Render(m.raisedBy(t)))
	}
	if v, ok := m.files.Verdicts[t.ID]; ok {
		lines = append(lines, "", stBold.Render("criteria")+stDim.Render(fmt.Sprintf(" %s (%d/%d met)", v.Verdict, v.Met(), len(v.Criteria))))
		for _, c := range v.Criteria {
			mark := phaseStyles[hc.PhaseIdle].Render("✓")
			if !c.Met {
				mark = stErrText.Render("✗")
			}
			lines = append(lines, "  "+mark+" "+firstLine(c.Text))
		}
	}
	if qa := m.qaLines(t.Body, w); len(qa) > 0 {
		lines = append(append(lines, ""), qa...)
	}
	if ev := m.eventLines(t.ID, 5, false); len(ev) > 0 {
		lines = append(append(lines, ""), ev...)
	}
	lines = append(append(lines, ""), m.bodyLines(t.Body, w)...)
	return wrapLines(lines, w)
}

// qaLines is the last question and answer recorded in body, in full, as markdown.
func (m *Model) qaLines(body []byte, w int) []string {
	var out []string
	for _, sec := range []string{job.QuestionHeading, job.AnswerHeading} {
		text := section(body, sec)
		if text == "" {
			continue
		}
		out = append(out, stBold.Render(strings.ToLower(sec)))
		for _, l := range m.md.render([]byte(text), w-2, m.light) {
			out = append(out, "  "+l)
		}
	}
	return out
}

// bodyLines is a spec's or ticket's body rendered as markdown.
func (m *Model) bodyLines(body []byte, w int) []string {
	return m.md.render(body, w, m.light)
}

// wrapLines wraps each line to w cells.
func wrapLines(lines []string, w int) []string {
	var out []string
	for _, l := range lines {
		if ansi.StringWidth(l) <= w {
			out = append(out, l)
			continue
		}
		out = append(out, strings.Split(ansi.Wrap(l, w, ""), "\n")...)
	}
	return out
}
