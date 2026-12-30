package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// The detail pane leads with what needs a person:
//
//	─ 00030  CI runs the tests on macOS ──────────────────── chore · try 1/3 ─
//	◆ needs input · 4h   worker t1k1 ● working   PR #67 ✗ tests failed: ci · auto-merge
//
//	┃ test-macos fails on one test, TestActionReapActiveForces. My guess is ...
//	┃                                         a answer · o open PR · f focus
//
//	Tickets  none
//	Verdict  ✓ satisfied 3/3
//	Recent   4h  merging → in-progress   PR checks failed (ci), attempt 1/3
//
// tab expands it with the PR's refs and checks, every ticket with its verdict and the full event
// list; tab again hides it.

// recentEvents is how many events the compact detail pane lists.
const recentEvents = 3

// maxEvents is how many events the expanded pane lists.
const maxEvents = 50

// labelW is the width of the detail pane's line labels ("Tickets  ").
const labelW = 9

// detailTitle is the pane's title rule: the serial and title, then the kind and try at the right.
func (m *Model) detailTitle(f *job.Job, w int) string {
	var right []string
	if k := kindSuffix(f); k != "" {
		right = append(right, k)
	}
	if f.Attempts > 0 {
		try := fmt.Sprintf("try %d", f.Attempts)
		if limit := m.maxAttempts(f); limit > 0 {
			try += fmt.Sprintf("/%d", limit)
		}
		right = append(right, try)
	}
	r := ""
	if len(right) > 0 {
		r = " " + strings.Join(right, " · ") + " ─"
	}
	rw := ansi.StringWidth(r)
	left := ansi.Truncate("─ "+f.ID()+"  "+f.Title()+" ", max(w-rw-1, 0), "… ")
	fill := max(w-ansi.StringWidth(left)-rw, 0)
	return stPaneTitle.Render(left) + stDim.Render(strings.Repeat("─", fill)+r)
}

// statusLine is the job's state on one line: its status and time in it, its worker (or
// graders), and its PR.
func (m *Model) statusLine(f *job.Job) string {
	glyph, st := statusGlyph(f.Status)
	parts := []string{st.Render(glyph + " " + strings.ReplaceAll(string(f.Status), "-", " "))}
	if since, ok := m.files.Since[ticket.JobID(f.Serial)]; ok {
		parts[0] += stDim.Render(" · " + age(m.now.Sub(since)))
	}
	if wk := m.workerText(f); wk != "" {
		parts = append(parts, wk)
	}
	if pr := m.prStatus(f); pr != "" {
		parts = append(parts, pr)
	} else if l, ok := m.state().AutoAccept(f); ok {
		parts = append(parts, stDim.Render("auto-accept ")+m.stateText(f, l))
	}
	return strings.Join(parts, "   ")
}

// statusGlyph is the glyph and style the status line leads a job in status s with.
func statusGlyph(s ticket.Status) (string, lipgloss.Style) {
	switch s {
	case ticket.InProgress, ticket.Grading, ticket.Review, ticket.Merging:
		return glyphWorking, stInfo
	case ticket.NeedsInput:
		return glyphInput, stWarn
	case ticket.Done:
		return glyphDone, stOK
	case ticket.Failed:
		return glyphFailed, stErrText
	case ticket.Superseded:
		return glyphDone, stDim
	case ticket.Draft:
		return glyphIdle, stDim
	}
	return glyphIdle, stText
}

// workerText is the status line's agents: the worker and its phase, and the graders by phase.
func (m *Model) workerText(f *job.Job) string {
	var parts []string
	if term, ok := m.state().Worker(f); ok {
		ls := term.LiveState()
		parts = append(parts, stDim.Render("worker ")+term.Address+" "+phaseStyle(ls.Phase).Render(phaseGlyph(ls.Phase))+" "+phase(ls))
	} else if f.Worker != "" {
		parts = append(parts, stDim.Render("worker ")+f.Worker+stDim.Render(" not seen"))
	} else if board.Active(f.Status) && f.Status != ticket.Grading && f.Status != ticket.Review && m.core == coreUp {
		parts = append(parts, stErrText.Render(glyphFailed+" no worker"))
	}
	if gs := m.state().Graders(f); len(gs) > 0 {
		parts = append(parts, stDim.Render("graders ")+phaseCounts(gs))
	}
	return strings.Join(parts, stDim.Render(" · "))
}

// prStatus is the status line's PR: its number, status and merge mode. A PR the watcher hasn't
// read yet is only its recorded reference.
func (m *Model) prStatus(f *job.Job) string {
	pr, ok := m.state().PR(f)
	switch {
	case !ok:
		return ""
	case pr.Text == "":
		return stDim.Render("PR ") + pr.URL
	}
	out := pr.Name + " " + toneStyles[pr.Tone].Render(toneGlyph(pr.Tone)+" "+pr.Text)
	if pr.AutoMerge {
		out += stDim.Render(" · auto-merge")
	}
	if pr.Stale {
		out += stDim.Render(" (stale)")
	}
	return out
}

// callout is what a job waits on a person for: the text, where it was raised, and the keys
// that act on it.
type callout struct {
	text  string
	where string
	keys  []string
}

// jobCallout is what f waits on a person for (board.State.Callout), with the keys that act on it.
func (m *Model) jobCallout(f *job.Job) (callout, bool) {
	bc, ok := m.state().Callout(f)
	if !ok {
		return callout{}, false
	}
	c := callout{text: bc.Text, keys: m.hints(bc.Actions)}
	if bc.On != (ticket.ID{}) {
		c.where = "asked on " + bc.On.String()
	}
	return c, true
}

// calloutLines renders c w cells wide: its text on the surface behind an accent bar, wrapped
// into at most a few lines, then where it was raised and its keys, which are clickable.
func calloutLines(c callout, w int) ([]string, [][]hit) {
	bar := stCursor.Render("┃")
	row := func(s string) string { return bar + onSurface(fit(s, w-1)) }
	var text []string
	for l := range strings.SplitSeq(strings.TrimSpace(c.text), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			text = append(text, l)
		}
	}
	text = wrapLines([]string{strings.Join(text, " ")}, w-3)
	if len(text) > questionLines {
		text = text[:questionLines]
		text[questionLines-1] = ansi.Truncate(text[questionLines-1], w-4, "") + "…"
	}
	var lines []string
	var hits [][]hit
	for _, l := range text {
		lines, hits = append(lines, row(" "+stText.Render(l))), append(hits, nil)
	}
	if len(c.keys) == 0 && c.where == "" {
		return lines, hits
	}
	keys := strings.Join(c.keys, " · ")
	where := " " + c.where
	kx := max(w-1-ansi.StringWidth(keys)-1, ansi.StringWidth(where)+2)
	var keyHits []hit
	x := 1 + kx
	for _, k := range c.keys {
		kw := ansi.StringWidth(k)
		if key, ok := hintKey(k); ok && x < w {
			keyHits = append(keyHits, hit{x0: x, x1: min(x+kw, w), t: target{kind: hitHint, key: key}})
		}
		x += kw + 3
	}
	pad := kx - ansi.StringWidth(where)
	lines = append(lines, row(stDim.Render(where)+strings.Repeat(" ", max(pad, 0))+stDim.Render(keys)))
	return lines, append(hits, keyHits)
}

// label is a detail line's label, padded to the labels' column.
func label(s string) string {
	return stBold.Render(fmt.Sprintf("%-*s", labelW, s))
}

// ticketsLine lists f's tickets on one line, a done one by its number and one to do with its
// title, each clickable to open the job view on it.
func ticketsLine(f *job.Job) (string, []hit) {
	if len(f.Tickets) == 0 {
		return label("Tickets") + stDim.Render("none"), nil
	}
	id := ticket.JobID(f.Serial)
	var parts []string
	var hits []hit
	x := labelW
	for i, t := range f.Tickets {
		item := fmt.Sprintf("%s %02d", glyphIdle, t.ID.Number)
		if t.Status == ticket.Done {
			item = stOK.Render(glyphDone) + stDim.Render(fmt.Sprintf(" %02d", t.ID.Number))
		} else {
			item += " " + t.Title
		}
		iw := ansi.StringWidth(item)
		hits = append(hits, hit{x0: x, x1: x + iw, t: target{kind: hitCheck, id: id, idx: i + 1}})
		parts = append(parts, item)
		x += iw + 2
	}
	return label("Tickets") + strings.Join(parts, "  "), hits
}

// verdictText renders a verdict: "✓ satisfied 3/3", and its first unmet criterion.
func verdictText(v grade.Verdict) string {
	glyph, st := glyphFailed, stErrText
	if v.Verdict == grade.Satisfied {
		glyph, st = glyphDone, stOK
	}
	out := st.Render(glyph+" "+v.Verdict) + stDim.Render(fmt.Sprintf(" %d/%d", v.Met(), len(v.Criteria)))
	for _, c := range v.Criteria {
		if !c.Met {
			return out + stDim.Render(" · ") + firstLine(c.Text)
		}
	}
	return out
}

// verdictLine is the job's verdict, or its tickets' by number, on one line; "" before grading.
func (m *Model) verdictLine(f *job.Job) string {
	if v, ok := m.files.Verdicts[ticket.JobID(f.Serial)]; ok {
		return label("Verdict") + verdictText(v)
	}
	var parts []string
	for _, t := range f.Tickets {
		if v, ok := m.files.Verdicts[t.ID]; ok {
			parts = append(parts, stDim.Render(fmt.Sprintf("%02d ", t.ID.Number))+verdictText(v))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return label("Verdict") + strings.Join(parts, stDim.Render("  ·  "))
}

// recentLines are f's last few events, newest first, leaving out any that repeat the callout.
func (m *Model) recentLines(f *job.Job, c callout) []string {
	var out []string
	for _, e := range m.eventEntries(ticket.JobID(f.Serial), true) {
		if len(out) == recentEvents {
			break
		}
		if repeats(e.ev.Detail, c.text) {
			continue
		}
		line := stDim.Render(fmt.Sprintf("%-4s", age(m.now.Sub(e.ev.TS)))) + " "
		if e.tickets != "job" {
			line += stJob.Render(e.tickets) + " "
		}
		line += fmt.Sprintf("%s → %s", orDash(e.ev.From), orDash(e.ev.To))
		if e.ev.Detail != "" {
			line += "   " + stDim.Render(firstLine(e.ev.Detail))
		}
		head := strings.Repeat(" ", labelW)
		if len(out) == 0 {
			head = label("Recent")
		}
		out = append(out, head+line)
	}
	return out
}

// repeats reports whether an event's detail says what the callout already does.
func repeats(detail, text string) bool {
	d, t := strings.TrimSpace(firstLine(detail)), strings.TrimSpace(text)
	if d == "" || t == "" {
		return false
	}
	return strings.Contains(t, d) || strings.Contains(d, strings.TrimSpace(firstLine(t)))
}

// detailLines is the detail pane's body for f, w cells wide, with each line's hits (x relative
// to the pane): the status line, holds and blockers, the callout, the tickets and verdict, then
// the recent events; expanded, the PR's refs and checks, every ticket and every event.
func (m *Model) detailLines(f *job.Job, w int) ([]string, [][]hit) {
	var lines []string
	var hits [][]hit
	add := func(l string, h []hit) {
		if h != nil {
			lines, hits = append(lines, l), append(hits, h)
			return
		}
		// A line of plain text wraps to the pane rather than being cut, so it can be read and
		// copied whole; a line with click targets keeps its layout.
		for _, wl := range wrapHanging(l, w) {
			lines, hits = append(lines, wl), append(hits, nil)
		}
	}
	add(m.statusLine(f), nil)
	held := m.heldInfo(f)
	if !m.expanded && len(held) > 1 {
		held = held[:1]
	}
	for _, l := range held {
		add(l, nil)
	}
	for _, l := range m.blockerLines(f) {
		add(l, nil)
	}
	c, waiting := m.jobCallout(f)
	if waiting {
		add("", nil)
		cl, ch := calloutLines(c, w)
		lines, hits = append(lines, cl...), append(hits, ch...)
	}
	add("", nil)
	if m.expanded {
		for _, l := range m.prInfo(f) {
			add(l, nil)
		}
		if f.Branch != "" {
			add(label("Branch")+f.Branch, nil)
		}
		for _, r := range f.TrackerRefs() {
			add(label(strings.ToUpper(r.Field[:1])+r.Field[1:])+r.Ref, nil)
		}
		if t, ok := m.state().Shaper(f); ok {
			add(label("Shaping")+t.Address+stDim.Render(" · live, B shows it"), nil)
		}
		if len(f.MergesAfter) > 0 {
			add(stBold.Render("Merges after"), nil)
			for _, l := range m.mergesAfterLines(f) {
				add("  "+l, nil)
			}
		}
		if !waiting {
			for _, l := range m.jobQA(f) {
				add(l, nil)
			}
		}
		for _, l := range m.reviewLines(f) {
			add(l, nil)
		}
		for _, l := range m.proposalLines(f) {
			add(l, nil)
		}
		add(label("Tickets"), nil)
		for _, l := range m.checklist(f) {
			add("  "+l, nil)
		}
		if evs := m.eventLines(ticket.JobID(f.Serial), maxEvents, true); len(evs) > 0 {
			add(label("Events"), nil)
			for _, l := range evs[1:] {
				add(l, nil)
			}
		}
		return lines, hits
	}
	add(ticketsLine(f))
	if v := m.verdictLine(f); v != "" {
		add(v, nil)
	}
	for _, l := range m.recentLines(f, c) {
		add(l, nil)
	}
	return lines, hits
}

// wrapHanging wraps a detail line to w cells, its continuation lines indented under its text: past
// its own indent and a label (label), or two cells in from its start.
func wrapHanging(l string, w int) []string {
	if ansi.StringWidth(l) <= w {
		return []string{l}
	}
	plain := []rune(ansi.Strip(l))
	lead := 0
	for lead < len(plain) && plain[lead] == ' ' {
		lead++
	}
	ind := lead + 2
	if lead == 0 && len(plain) > labelW && plain[labelW-1] == ' ' && plain[labelW-2] == ' ' {
		ind = labelW
	}
	ind = min(ind, w/2)
	out := strings.Split(ansi.Wrap(l, w-ind, ""), "\n")
	for i := 1; i < len(out); i++ {
		out[i] = strings.Repeat(" ", ind) + strings.TrimLeft(out[i], " ")
	}
	return out
}

// blockerLines name the unfinished jobs f waits on, one per line.
func (m *Model) blockerLines(f *job.Job) []string {
	var out []string
	for _, b := range f.BlockedBy {
		bf := m.files.Jobs[b]
		text := ""
		switch {
		case bf == nil:
			text = job.FormatSerial(b) + " missing"
		case job.Resolved(b, m.job):
			continue
		case bf.Status == ticket.Superseded:
			text = fmt.Sprintf("%s %s · superseded by %s", bf.ID(), bf.Title(), supersededText(bf))
		case bf.Status != ticket.Done:
			text = fmt.Sprintf("%s %s · %s", bf.ID(), bf.Title(), bf.Status)
		default:
			continue
		}
		head := glyphBlocked + " blocked by "
		if len(out) > 0 {
			head = strings.Repeat(" ", ansi.StringWidth(head))
		}
		out = append(out, stWarn.Render(head+text))
	}
	return out
}

// checklist is f's tickets as a checklist, each with its verdict and unmet criteria.
func (m *Model) checklist(f *job.Job) []string {
	var out []string
	for _, t := range f.Tickets {
		line := checkItem(t)
		v, ok := m.files.Verdicts[t.ID]
		if !ok {
			out = append(out, line)
			continue
		}
		out = append(out, line+stDim.Render(" · ")+v.Verdict+stDim.Render(fmt.Sprintf(" (%d/%d met)", v.Met(), len(v.Criteria))))
		for _, c := range v.Criteria {
			if !c.Met {
				out = append(out, "    "+stErrText.Render(glyphFailed)+" "+firstLine(c.Text))
			}
		}
	}
	if len(out) == 0 {
		out = append(out, stDim.Render("none"))
	}
	return out
}
