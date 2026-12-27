package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/ticket"
)

// The board's global state lives on its first and last lines: the header holds the project, the
// drafts waiting, and on its right the core's state and the open concerns; the status bar holds
// the notice, the reconciler's last pass and rotor's version. Neither belongs to the selected job.

// headPart is one word group of the header. drop orders what goes when the line is too narrow:
// the highest first, 0 never.
type headPart struct {
	text string // styled
	drop int
	// tight parts follow the one before with one space, not two: they belong to it.
	tight bool
	// dot parts follow the one before with a muted " · ": they sit beside it in a list.
	dot bool
	t   *target // what a click on it does, if anything
}

// The header's parts by when they drop: the terminal count first, then the draft hint. The rest
// go only on a line too narrow even for them, from the least important (the ship states before
// the goals, the goals before the inbox); the core goes last.
const (
	dropTerms = 10 - iota
	dropDraftHint
	dropProject
	dropDrafts
	dropShip
	dropGoals
	dropInbox
	dropCore
)

// header renders the header in w cells, recording its badges' hits on row 0: the project when it
// isn't rotor, the kanban's draft count, the open goals with their spend (goalsPart, a click
// opens the Goals view) and each shipped repo's state (shipParts) on the left; the core's state, the inbox badge and the
// terminal count on the right. It drops parts rather than cut one mid-word.
func (m *Model) header(w int) string {
	var left []headPart
	if p := m.opts.Project; p != "" && p != "rotor" {
		left = append(left, headPart{text: p, drop: dropProject})
	}
	if n := m.count(ticket.Draft); n > 0 && m.kanban && !m.showDrafts {
		b := &target{kind: hitHint, key: "b"}
		left = append(left, headPart{text: stDim.Render(fmt.Sprintf("%d draft%s", n, plural(n))), drop: dropDrafts, t: b},
			headPart{text: stDim.Render("(b)"), drop: dropDraftHint, t: b, tight: true})
	}
	if s, ok := m.goalsPart(); ok {
		left = append(left, headPart{text: s, drop: dropGoals, t: &target{kind: hitGoal}})
	}
	left = append(left, m.shipParts()...)
	var right []headPart
	switch m.core {
	case coreConnecting:
		right = []headPart{{text: stDim.Render("connecting"), drop: dropCore}}
	case coreUp:
		right = []headPart{{text: stOK.Render("● core"), drop: dropCore}}
	case coreDown:
		right = []headPart{{text: stErrText.Render("✗ core"), drop: dropCore}}
	}
	if n := len(m.openConcerns()); n > 0 {
		right = append(right, headPart{text: stBlocker.Render(fmt.Sprintf("✉ %d", n)), drop: dropInbox, dot: true, t: &target{kind: hitInbox}})
	}
	if m.core == coreUp {
		n := len(m.mirror.Terminals)
		right = append(right, headPart{text: stDim.Render(fmt.Sprintf("%d term%s", n, plural(n))), drop: dropTerms, dot: true})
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
				x += ansi.StringWidth(sep)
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
	if p.dot {
		return stDim.Render(" · ")
	}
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
			n += ansi.StringWidth(partSep(p))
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
// and, on the right, muted, the reconciler's last pass and next on a board that hosts it, then
// rotor's version (with the newer release, "0.5.0 → 0.6.0", when Options.Latest is newer). The
// version goes first when room runs out, then the reconciler's part is cut; the version is not
// shown beside a confirmation.
func (m *Model) statusBar(w int) string {
	notice, st := m.notice, stDim
	switch {
	case m.mode == modeConfirm:
		notice, st = m.confirm.prompt, stWarnBand
	case m.noticeErr:
		st = stErrText
	}
	recon := m.reconStatus()
	ver := ""
	if m.opts.Version != "" && m.mode != modeConfirm {
		ver = m.versionPart()
	}
	nw := ansi.StringWidth(notice)
	if notice != "" {
		nw += 3
	}
	room := w - nw
	var right string
	switch {
	case recon != "" && room >= minRecon:
		right = recon + stDim.Render(" · ") + ver
		if ver == "" || ansi.StringWidth(right) > room {
			right = ansi.Truncate(recon, room, "…")
		}
	case recon == "" && ver != "" && ansi.StringWidth(ver) <= room:
		right = ver
	}
	if right == "" {
		return st.Render(fit(notice, w))
	}
	left := ""
	if notice != "" {
		left = st.Render(notice) + "   "
	}
	return left + strings.Repeat(" ", room-ansi.StringWidth(right)) + right
}

// versionPart is rotor's version, muted, followed by the newer release in the warning tone
// ("0.5.0 → 0.6.0") when the cached latest release is newer.
func (m *Model) versionPart() string {
	v, latest := m.opts.Version, m.opts.Latest
	if !doctor.Newer(latest, v) {
		return stDim.Render(v)
	}
	if !strings.HasPrefix(v, "v") {
		latest = strings.TrimPrefix(latest, "v")
	}
	return stDim.Render(v) + stWarn.Render(" → "+latest)
}
