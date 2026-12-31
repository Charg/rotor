package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/goal"
)

// The Goals view's detail pane ends with the goal's tick timeline, newest first: the running tick
// (its record, not yet collected) then each collected tick's log, one line each, "n  age  trigger
// → summary". [ and ] move the timeline's selection (tickSel, its tick's number; 0 the newest) and
// tab (tickOpen) expands the selected tick under it: its triggers, measure before → after, cost and
// session, the actions with their reasons (the commands the event log has that its result doesn't
// list flagged as unreported), the notes it acknowledged and why it failed.

// tickEntry is one tick of a goal's timeline: a collected one's log, or the running one's record.
type tickEntry struct {
	n   int
	log *director.TickLog
	rec *director.TickRecord
}

// timeline is goal g's ticks, newest first: its latest record while it isn't collected (no log
// of its number yet), then its collected ticks.
func timeline(g *board.GoalInfo) []tickEntry {
	var out []tickEntry
	if r := g.Tick; r != nil && !slices.ContainsFunc(g.Ticks, func(t director.TickLog) bool { return t.N == r.N }) {
		out = append(out, tickEntry{n: r.N, rec: r})
	}
	for i := range g.Ticks {
		out = append(out, tickEntry{n: g.Ticks[i].N, log: &g.Ticks[i]})
	}
	return out
}

// selectedTick is the timeline's selected tick of goal g: tickSel's, else the newest.
func (m *Model) selectedTick(g *board.GoalInfo) (tickEntry, bool) {
	if g == nil {
		return tickEntry{}, false
	}
	ts := timeline(g)
	if len(ts) == 0 {
		return tickEntry{}, false
	}
	for _, t := range ts {
		if t.n == m.tickSel {
			return t, true
		}
	}
	return ts[0], true
}

// moveTick moves the timeline's selection d ticks older (d > 0) or newer, stopping at its ends.
func (m *Model) moveTick(d int) {
	g := m.selectedGoal()
	cur, ok := m.selectedTick(g)
	if !ok {
		return
	}
	ts := timeline(g)
	i := slices.IndexFunc(ts, func(t tickEntry) bool { return t.n == cur.n }) + d
	m.tickSel = ts[min(max(i, 0), len(ts)-1)].n
}

// maxTicks is how many ticks the timeline lists.
const maxTicks = 12

// triggersText names a tick's triggers: "job-done 00118, measure".
func triggersText(ts []director.Trigger) string {
	if len(ts) == 0 {
		return "-"
	}
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = t.String()
	}
	return strings.Join(parts, ", ")
}

// tickLines are goal g's timeline, w cells wide, with each line's hit (a click selects the tick):
// "Ticks", then a line per tick, newest first, the selected one marked when tickOpen.
func (m *Model) tickLines(g *board.GoalInfo, w int) ([]string, [][]hit) {
	ts := timeline(g)
	if len(ts) == 0 {
		return []string{label("Ticks") + stDim.Render("none yet")}, [][]hit{nil}
	}
	sel, _ := m.selectedTick(g)
	lines := []string{stBold.Render("Ticks")}
	hits := [][]hit{nil}
	width := len(fmt.Sprint(ts[0].n))
	for _, t := range ts[:min(len(ts), maxTicks)] {
		mark := "  "
		if m.tickOpen && t.n == sel.n {
			mark = stCursor.Render("▸ ")
		}
		line := mark + stJob.Render(fmt.Sprintf("%*d", width, t.n)) + "  "
		switch {
		case t.log != nil:
			line += stDim.Render(fmt.Sprintf("%-4s", age(m.now.Sub(t.log.Started)))) + triggersText(t.log.Triggers) + " → " + tickOutcome(*t.log)
		default:
			line += stDim.Render(fmt.Sprintf("%-4s", age(m.now.Sub(t.rec.Started)))) + triggersText(t.rec.Triggers) + " → " + m.recordState(g)
		}
		lines = append(lines, fit(line, w))
		hits = append(hits, []hit{{x0: 0, x1: w, t: target{kind: hitTick, key: g.Goal.Slug, idx: t.n}}})
	}
	if n := len(ts) - maxTicks; n > 0 {
		lines, hits = append(lines, stDim.Render(fmt.Sprintf("  … %d older", n))), append(hits, nil)
	}
	return lines, hits
}

// tickOutcome is what a collected tick came to: its summary, or why it failed or was refused.
func tickOutcome(t director.TickLog) string {
	switch t.State {
	case director.TickFailed:
		return stErrText.Render(glyphFailed + " " + firstLine(orDash(t.Problem)))
	case director.TickRefused:
		return stHeld.Render("refused: " + firstLine(orDash(t.Problem)))
	}
	if t.Summary == "" {
		return stDim.Render("(no summary)")
	}
	return firstLine(t.Summary)
}

// recordState is where goal g's uncollected tick is: running, or ended and waiting to be read.
func (m *Model) recordState(g *board.GoalInfo) string {
	switch m.tickState(g).State {
	case director.TickRunning:
		return stInfo.Render(glyphWorking + " running")
	case director.TickEnded:
		return stDim.Render("ended, to be read")
	}
	return stDim.Render(string(g.Tick.State))
}

// tickDetail is the expanded tick t of goal g, w cells wide: a rule naming it, then its triggers,
// its measure before → after, its cost, session and time, its summary, the actions it reported
// with their reasons, the commands the log has that it didn't report (flagged), the steering notes
// it acknowledged, and why it failed.
func (m *Model) tickDetail(g *board.GoalInfo, t tickEntry, w int) []string {
	title := fmt.Sprintf("─ tick %d ", t.n)
	if t.rec != nil && t.rec.Retry || t.log != nil && t.log.Retry {
		title += "(retry) "
	}
	out := []string{stPaneTitle.Render(title) + stDim.Render(strings.Repeat("─", max(w-ansi.StringWidth(title), 0)))}
	add := func(l string) { out = append(out, wrapHanging(l, w)...) }
	if t.rec != nil {
		r := t.rec
		add(label("Triggers") + triggersText(r.Triggers))
		add(label("State") + m.recordState(g) + stDim.Render(" · started "+age(m.now.Sub(r.Started))+" ago"))
		var where []string
		if r.Terminal != "" {
			where = append(where, "terminal "+r.Terminal)
		}
		if r.Session != "" {
			where = append(where, "session "+r.Session)
		}
		if len(where) > 0 {
			add(label("Agent") + strings.Join(where, " · "))
		}
		if len(r.Notes) > 0 {
			add(label("Notes") + "to acknowledge: " + strings.Join(r.Notes, ", "))
		}
		return out
	}
	l := t.log
	add(label("Triggers") + triggersText(l.Triggers))
	if l.MeasureBefore != nil || l.MeasureAfter != nil {
		add(label("Measure") + pointText(l.MeasureBefore) + " → " + pointText(l.MeasureAfter))
	}
	cost := action.Dollars(roundCents(l.Cost))
	if l.CostErr != "" {
		cost = stErrText.Render("unknown: " + firstLine(l.CostErr))
	}
	parts := []string{cost}
	if l.Session != "" {
		parts = append(parts, "session "+l.Session)
	}
	if !l.Ended.IsZero() && !l.Started.IsZero() {
		parts = append(parts, age(l.Ended.Sub(l.Started)))
	}
	add(label("Cost") + strings.Join(parts, stDim.Render(" · ")))
	if l.Summary != "" {
		add(label("Summary") + strings.Join(strings.Fields(l.Summary), " "))
	}
	if l.Checkpoint != "" {
		add(label("Checkpt") + stHeld.Render(l.Checkpoint))
	}
	if l.Idle != "" {
		add(label("Idle") + l.Idle)
	}
	cw := 0
	for _, a := range l.Actions {
		cw = max(cw, ansi.StringWidth(didText(a.Command, a.Job)))
	}
	for _, u := range l.Unreported {
		cw = max(cw, ansi.StringWidth(didText(u.Command, u.Job)))
	}
	head := label("Actions")
	if len(l.Actions)+len(l.Unreported) == 0 {
		add(head + stDim.Render("none"))
	}
	for _, a := range l.Actions {
		add(head + fmt.Sprintf("%-*s", cw, didText(a.Command, a.Job)) + "  " + stDim.Render(a.Reason))
		head = strings.Repeat(" ", labelW)
	}
	for _, u := range l.Unreported {
		add(head + stHeld.Render(fmt.Sprintf("%-*s", cw, didText(u.Command, u.Job))+"  "+glyphHeld+" unreported: the log has it, the result doesn't"))
		head = strings.Repeat(" ", labelW)
	}
	for i, n := range l.Notes {
		h := strings.Repeat(" ", labelW)
		if i == 0 {
			h = label("Notes")
		}
		add(h + stJob.Render(n.ID) + " " + n.Response)
	}
	if l.Problem != "" {
		add(label("Problem") + stErrText.Render(l.Problem))
	}
	return out
}

// didText names a command a tick ran: "job new 00122".
func didText(cmd, job string) string {
	if job == "" {
		return cmd
	}
	return cmd + " " + job
}

// pointText is a measure point, "-" for none.
func pointText(p *goal.Point) string {
	if p == nil {
		return "-"
	}
	return p.String()
}

// roundCents rounds dollars to the cent.
func roundCents(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }
