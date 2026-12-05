package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

// The board's global state lives on its first and last lines: the header names rotor, the drafts
// and open concerns waiting and the core's state; the status bar holds the notice and the
// reconciler's last pass. Neither belongs to the selected job.

// headPart is one word group of the header. drop orders what goes when the line is too narrow:
// the highest first, 0 never.
type headPart struct {
	text string // styled
	drop int
	// tight parts follow the one before with one space, not two: they belong to it.
	tight bool
	t     *target // what a click on it does, if anything
}

// The header's parts by when they drop: the terminal count first, then the draft hint, then the
// version. The rest go only on a line too narrow even for them, from the least important.
const (
	dropTerms = 9 - iota
	dropDraftHint
	dropVersion
	dropProject
	dropDrafts
	dropInbox
	dropCore
)

// header renders the header in w cells, recording its badges' hits on row 0: rotor's version (and
// the project when it isn't rotor), the draft count, the inbox badge, and the core's state on the
// right. It drops parts rather than cut one mid-word.
func (m *Model) header(w int) string {
	left := []headPart{{text: stPill.Render(" rotor ")}}
	if p := m.opts.Project; p != "" && p != "rotor" {
		left = append(left, headPart{text: p, drop: dropProject, tight: true})
	}
	if m.opts.Version != "" {
		left = append(left, headPart{text: stDim.Render(m.opts.Version), drop: dropVersion, tight: true})
	}
	if n := m.count(ticket.Draft); n > 0 && m.kanban && !m.showDrafts {
		b := &target{kind: hitHint, key: "b"}
		left = append(left, headPart{text: stDim.Render(fmt.Sprintf("%d draft%s", n, plural(n))), drop: dropDrafts, t: b},
			headPart{text: stDim.Render("(b)"), drop: dropDraftHint, t: b, tight: true})
	}
	if n := len(m.openConcerns()); n > 0 {
		left = append(left, headPart{text: stBlocker.Render(fmt.Sprintf("✉ %d", n)), drop: dropInbox, t: &target{kind: hitInbox}})
	}
	var right []headPart
	switch m.core {
	case coreConnecting:
		right = []headPart{{text: stDim.Render("connecting"), drop: dropCore}}
	case coreUp:
		n := len(m.mirror.Terminals)
		right = []headPart{{text: stOK.Render("● core"), drop: dropCore},
			{text: stDim.Render(fmt.Sprintf("· %d term%s", n, plural(n))), drop: dropTerms, tight: true}}
	case coreDown:
		right = []headPart{{text: stErrText.Render("✗ core"), drop: dropCore}}
	}
	for level := dropTerms; ; level-- {
		l, r := partsWidth(left), partsWidth(right)
		if r > 0 {
			r += 2
		}
		if l+r <= w || level == 0 {
			break
		}
		left, right = dropParts(left, level), dropParts(right, level)
	}
	var b strings.Builder
	x := 0
	write := func(parts []headPart) {
		for i, p := range parts {
			if i > 0 {
				sep := partSep(p)
				b.WriteString(sep)
				x += len(sep)
			}
			pw := ansi.StringWidth(p.text)
			if p.t != nil {
				m.addHit(x, 0, x+pw, 1, *p.t)
			}
			b.WriteString(p.text)
			x += pw
		}
	}
	write(left)
	if len(right) > 0 {
		gap := w - x - partsWidth(right)
		b.WriteString(strings.Repeat(" ", gap))
		x += gap
		write(right)
	}
	return fit(b.String(), w)
}

// partSep is what goes before p when a part precedes it.
func partSep(p headPart) string {
	if p.tight {
		return " "
	}
	return "  "
}

// partsWidth is how wide parts are, laid out with their separators.
func partsWidth(parts []headPart) int {
	n := 0
	for i, p := range parts {
		if i > 0 {
			n += len(partSep(p))
		}
		n += ansi.StringWidth(p.text)
	}
	return n
}

// dropParts removes the parts that drop at level.
func dropParts(parts []headPart, level int) []headPart {
	var out []headPart
	for _, p := range parts {
		if p.drop != level {
			out = append(out, p)
		}
	}
	return out
}

// openConcerns are the concern inbox's open concerns, whatever the filter.
func (m *Model) openConcerns() []*ticket.Ticket {
	inbox := m.inbox()
	if inbox == nil {
		return nil
	}
	var out []*ticket.Ticket
	for _, t := range inbox.Tickets {
		if t.Status != ticket.Done {
			out = append(out, t)
		}
	}
	return out
}

// minRecon is the narrowest the status bar keeps the reconciler's part, beside a notice.
const minRecon = 20

// statusBar renders the bottom line in w cells: the notice (or the open confirmation) on the left
// and, on a board that hosts the reconciler, its last pass and next on the right, muted. The
// reconciler's part is cut first.
func (m *Model) statusBar(w int) string {
	notice, st := m.notice, stDim
	switch {
	case m.mode == modeConfirm:
		notice, st = m.confirm.prompt, stWarnBand
	case m.noticeErr:
		st = stErrText
	}
	recon := m.reconStatus()
	nw := ansi.StringWidth(notice)
	if notice != "" {
		nw += 3
	}
	room := w - nw
	if recon == "" || room < minRecon {
		return st.Render(fit(notice, w))
	}
	recon = ansi.Truncate(recon, room, "…")
	left := ""
	if notice != "" {
		left = st.Render(notice) + "   "
	}
	return left + strings.Repeat(" ", room-ansi.StringWidth(recon)) + recon
}
