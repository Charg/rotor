package tui

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// GoalInfo is one goal as the board shows it (Files.Goals): its goal.md, its live spend, its
// measure history and its director's records.
type GoalInfo struct {
	Goal *goal.Goal
	// Spend is what the goal's jobs and ticks have spent, in dollars (cost.GoalSpend), and
	// SpendErr why it couldn't be read. A draft goal has spent nothing and isn't read.
	Spend    float64
	SpendErr string
	// Measures is its measure history, oldest first, err points included (goal.Measures).
	Measures []goal.Point
	// Tick is its director's latest tick record (director.TickPath), nil before its first tick.
	Tick *director.TickRecord
	// Ticks are its collected ticks' logs (director.TickLogPath), newest first.
	Ticks []director.TickLog
}

// loadGoals reads every goal under data with what the board shows of it. A goal.md that doesn't
// parse, or a record that doesn't, is an error beside the rest.
func loadGoals(data string, jobs []*job.Job, evs []events.Event, cache *cost.SpendCache) ([]GoalInfo, []error) {
	goals, problems, err := goal.List(data)
	if err != nil {
		return nil, []error{err}
	}
	var errs []error
	for _, p := range problems {
		errs = append(errs, p)
	}
	out := make([]GoalInfo, 0, len(goals))
	for _, g := range goals {
		gi := GoalInfo{Goal: g}
		if g.Status != goal.Draft {
			sp, err := cost.GoalSpend(evs, cost.Goal{Slug: g.Slug, Jobs: job.GoalSerials(jobs, g.Slug)}, cache)
			if err != nil {
				gi.SpendErr = err.Error()
			} else {
				gi.Spend = sp.Dollars()
			}
		}
		if gi.Measures, err = goal.Measures(data, g.Slug); err != nil {
			errs = append(errs, err)
		}
		switch rec, ok, err := director.ReadTick(data, g.Slug); {
		case err != nil:
			errs = append(errs, err)
		case ok:
			gi.Tick = &rec
		}
		if gi.Ticks, err = readTickLogs(data, g.Slug); err != nil {
			errs = append(errs, err)
		}
		out = append(out, gi)
	}
	return out, errs
}

// readTickLogs reads goal slug's collected ticks (state/director/<slug>/ticks/), newest first.
func readTickLogs(data, slug string) ([]director.TickLog, error) {
	paths, err := filepath.Glob(filepath.Join(data, goal.StateDir, slug, "ticks", "*.json"))
	if err != nil {
		return nil, err
	}
	var out []director.TickLog
	var errs []error
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var t director.TickLog
		if err := json.Unmarshal(b, &t); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b director.TickLog) int { return cmp.Compare(b.N, a.N) })
	return out, errors.Join(errs...)
}

// glyphGoal leads a goal's card and its detail pane's status line.
const glyphGoal = "◎"

// goalStyle is the style a goal in status s is drawn in.
func goalStyle(s goal.Status) lipgloss.Style {
	switch s {
	case goal.Active:
		return stInfo
	case goal.Held:
		return stHeld
	case goal.Confirm:
		return stWarn
	case goal.Done:
		return stOK
	}
	return stDim
}

// goalStatusText is a goal's status, and why it is held: "held: budget".
func goalStatusText(g *goal.Goal) string {
	if g.Status == goal.Held && g.Hold != "" {
		return "held: " + string(g.Hold)
	}
	if g.Status == goal.Confirm {
		return "done?"
	}
	return string(g.Status)
}

// goals are the goals the Goals view lists: those that pass the filter.
func (m *Model) goals() []*GoalInfo {
	var out []*GoalInfo
	for i := range m.files.Goals {
		if g := &m.files.Goals[i]; m.matchesGoal(g) {
			out = append(out, g)
		}
	}
	return out
}

// matchesGoal reports whether a goal passes the filter, on its slug, title or status.
func (m *Model) matchesGoal(g *GoalInfo) bool {
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	if q == "" {
		return true
	}
	for _, s := range []string{g.Goal.Slug, g.Goal.Title(), string(g.Goal.Status)} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// goalGroup is one section of the Goals view's list.
type goalGroup struct {
	title string
	goals []*GoalInfo
	rail  *lipgloss.Style
}

// goalGroups are the Goals view's sections: Needs you (every goal with a goalCallout), Goals (the
// rest of the open ones) and Closed (done and abandoned). Empty sections are left out.
func (m *Model) goalGroups() []goalGroup {
	needs := goalGroup{title: "Needs you", rail: &stRailWarn}
	open := goalGroup{title: "Goals", rail: &stRailInfo}
	closed := goalGroup{title: "Closed", rail: &stRailMuted}
	for _, g := range m.goals() {
		switch _, ok := m.goalCallout(g); {
		case ok:
			needs.goals = append(needs.goals, g)
		case g.Goal.Status.Final():
			closed.goals = append(closed.goals, g)
		default:
			open.goals = append(open.goals, g)
		}
	}
	var out []goalGroup
	for _, s := range []goalGroup{needs, open, closed} {
		if len(s.goals) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// goalOrder is the slugs of the Goals view's cards, in list order.
func (m *Model) goalOrder() []string {
	var out []string
	for _, s := range m.goalGroups() {
		for _, g := range s.goals {
			out = append(out, g.Goal.Slug)
		}
	}
	return out
}

// selectedGoal is the goal under the Goals view's cursor, nil when the view is closed or empty.
func (m *Model) selectedGoal() *GoalInfo {
	if !m.goalsOpen {
		return nil
	}
	for _, g := range m.goals() {
		if g.Goal.Slug == m.goalSel {
			return g
		}
	}
	return nil
}

// fixGoalSel keeps the Goals view's cursor on a listed goal, falling back to the first, and its
// selected tick on one the goal has.
func (m *Model) fixGoalSel() {
	order := m.goalOrder()
	if !slices.Contains(order, m.goalSel) {
		m.goalSel = ""
		if len(order) > 0 {
			m.goalSel = order[0]
		}
	}
	if g := m.selectedGoal(); g == nil || !slices.ContainsFunc(timeline(g), func(t tickEntry) bool { return t.n == m.tickSel }) {
		m.tickSel = 0
	}
}

// moveGoal moves the Goals view's cursor d goals down the list, stopping at its ends.
func (m *Model) moveGoal(d int) {
	order := m.goalOrder()
	if len(order) == 0 {
		return
	}
	i := max(slices.Index(order, m.goalSel), 0) + d
	m.goalSel = order[min(max(i, 0), len(order)-1)]
	m.tickSel = 0
}

// openGoals shows the Goals view (g g) in place of the board, on goal slug when it is given,
// remembering the board's selection for when it closes. It closes the inbox view first.
func (m *Model) openGoals(slug string) {
	if m.inboxOpen {
		m.closeInbox()
	}
	if !m.goalsOpen {
		m.goalsOpen, m.boardSel = true, m.sel
		m.sel = ticket.ID{}
	}
	if slug != "" {
		m.goalSel, m.tickSel = slug, 0
	}
	m.fixGoalSel()
}

// closeGoals returns from the Goals view to the board, where its cursor was.
func (m *Model) closeGoals() {
	m.goalsOpen = false
	m.sel = m.boardSel
	m.fixSelection()
}

// goalJobs are the jobs whose goal field names slug, by serial.
func (m *Model) goalJobs(slug string) []*job.Job {
	var out []*job.Job
	for _, f := range m.cards() {
		if f.Goal == slug {
			out = append(out, f)
		}
	}
	return out
}

// goalShare is goal slug's worker share (goal.Shares of max_workers by goal.Weights), its weight
// and the weights' total; ok is false when the goal doesn't share (not active, held or confirm).
func (m *Model) goalShare(slug string) (share, weight, total int, ok bool) {
	gs := make([]*goal.Goal, len(m.files.Goals))
	for i := range m.files.Goals {
		gs[i] = m.files.Goals[i].Goal
	}
	weights := goal.Weights(gs, m.opts.Config.AdhocWeight)
	weight, ok = weights[slug]
	if !ok {
		return 0, 0, 0, false
	}
	for _, w := range weights {
		total += max(w, 0)
	}
	return goal.Shares(m.opts.Config.MaxWorkers, weights)[slug], weight, total, true
}

// goalRunning counts goal slug's jobs that have a worker or judges at work (active).
func (m *Model) goalRunning(slug string) int {
	n := 0
	for _, f := range m.goalJobs(slug) {
		if active(f.Status) {
			n++
		}
	}
	return n
}

// lastPoint is the goal's last usable measure point.
func lastPoint(g *GoalInfo) (goal.Point, bool) {
	for _, p := range slices.Backward(g.Measures) {
		if p.Err == "" {
			return p, true
		}
	}
	return goal.Point{}, false
}

// goalWait is the reconciler's last word on why goal slug's tick waits (reconcile.Record.Goals).
func (m *Model) goalWait(slug string) (reconcile.Wait, bool) {
	if m.files.Decision == nil {
		return reconcile.Wait{}, false
	}
	for _, w := range m.files.Decision.Goals {
		if w.Goal == slug {
			return w, true
		}
	}
	return reconcile.Wait{}, false
}

// tickState is where goal g's latest tick is: its record joined with its terminal
// (TickRecord.Last), TickNone before its first.
func (m *Model) tickState(g *GoalInfo) director.LastTick {
	if g.Tick == nil {
		return director.LastTick{}
	}
	term, found := m.mirror.Terminals[g.Tick.Terminal]
	return g.Tick.Last(term, found, m.now)
}

// directorState is what goal g's director is doing, short, for its card: a running tick, one
// ended and waiting to be read, a goal not ticking (draft, held, done?, closed), a tick held
// back ("tick in 3m"), else idle.
func (m *Model) directorState(g *GoalInfo) (string, lipgloss.Style) {
	switch last := m.tickState(g); last.State {
	case director.TickRunning:
		return fmt.Sprintf("tick %d running", last.N), stInfo
	case director.TickEnded:
		return fmt.Sprintf("tick %d ended", last.N), stDim
	}
	if g.Goal.Status != goal.Active {
		return goalStatusText(g.Goal), goalStyle(g.Goal.Status)
	}
	if w, ok := m.goalWait(g.Goal.Slug); ok {
		if w.Until.After(m.now) {
			return "tick in " + age(w.Until.Sub(m.now)), stDim
		}
		return "tick waits", stHeld
	}
	return "idle", stDim
}

// goalCallout is what goal g waits on a person for: a held goal (why, and what lifts it), one
// the director proposed done (accept or reopen), or an active goal past its budget warning.
// A goal is under Needs you exactly when it returns one; its keys are a subset of goalHints.
func (m *Model) goalCallout(g *GoalInfo) (callout, bool) {
	keys := func(want ...string) []string {
		var out []string
		for _, h := range m.goalHints(g) {
			if slices.Contains(want, h) {
				out = append(out, h)
			}
		}
		return out
	}
	gl := g.Goal
	switch gl.Status {
	case goal.Held:
		text := "held: " + string(gl.Hold)
		if gl.Hold == goal.HoldBudget {
			text += " · spent " + action.Dollars(math.Round(g.Spend*100)/100) + " of " + action.Dollars(gl.Budget.Total) + ": raise the budget, then resume"
			return callout{text: text, keys: keys("b budget", "p resume")}, true
		}
		if d := m.goalEventDetail(gl.Slug, string(goal.Held)); d != "" {
			text += " · " + d
		}
		switch gl.Hold {
		case goal.HoldTickFailed:
			return callout{text: text, keys: keys("l transcript", "c fork", "p resume")}, true
		}
		return callout{text: text, keys: keys("p resume", "n note")}, true
	case goal.Confirm:
		text := "the director proposes done"
		if d := m.goalEventDetail(gl.Slug, string(goal.Confirm)); d != "" {
			text += ": " + d
		}
		if p, ok := lastPoint(g); ok && gl.Measure != nil {
			text += " · measure " + p.String()
		}
		return callout{text: text, keys: keys("a accept", "r reopen")}, true
	case goal.Active:
		if b := gl.Budget; b.Total > 0 && g.Spend >= warnAt(b)*b.Total {
			return callout{text: fmt.Sprintf("budget warning: spent %s of %s (%.0f%%)", action.Dollars(g.Spend), action.Dollars(b.Total), 100*g.Spend/b.Total),
				keys: keys("b budget", "p pause")}, true
		}
	}
	return callout{}, false
}

// warnAt is the fraction of a budget its warning is at: budget.warn, else director.DefaultWarn.
func warnAt(b goal.Budget) float64 {
	if b.Warn > 0 {
		return b.Warn
	}
	return director.DefaultWarn
}

// goalEventDetail is the detail of the goal's last move into status to, from the event log.
func (m *Model) goalEventDetail(slug, to string) string {
	key := goal.EventKey(slug)
	for _, e := range slices.Backward(m.files.Events) {
		if e.Ticket == key && e.To == to {
			return firstLine(e.Detail)
		}
	}
	return ""
}

// goalCalloutGoals are the goals with a goalCallout that pass the filter, which the attention
// list puts at the top of Needs you.
func (m *Model) goalCalloutGoals() []*GoalInfo {
	var out []*GoalInfo
	for _, g := range m.goals() {
		if _, ok := m.goalCallout(g); ok {
			out = append(out, g)
		}
	}
	return out
}

// goalCalloutBlock is goal g as the attention list shows it under Needs you, w cells wide: a card
// of its glyph, slug and title, then its callout's text, the whole card a hit that opens the Goals
// view on it, where its keys are.
//
//	◎ docs-site  Move the docs to the new site (g g)
//	◆ held: budget · spent $101.20 of $100: raise the budget, then resume
func (m *Model) goalCalloutBlock(g *GoalInfo, w int) block {
	c, _ := m.goalCallout(g)
	title := goalStyle(g.Goal.Status).Render(glyphGoal) + " " + stText.Render(g.Goal.Slug+"  "+g.Goal.Title()) + stDim.Render(" (g g)")
	text := stWarn.Render(glyphInput + " " + strings.Join(strings.Fields(c.text), " "))
	card := []hit{{x0: 0, x1: w, t: target{kind: hitGoal, key: g.Goal.Slug}}}
	return block{lines: []string{cardLine(title, w, false), cardLine(text, w, false), ""}, hits: [][]hit{card, card}}
}

// goalCard renders goal g for the Goals view's list, w cells wide: its glyph, slug and title,
// then its measure bar and point, spend against budget, worker share and director state.
//
//	◎ port-to-go  Rewrite X from Python to Go
//	▆▆▆▆▆░░░░░ 62/120 · $111/$350 · ●● 2/4 · idle
func (m *Model) goalCard(g *GoalInfo, w int) []string {
	sel := g.Goal.Slug == m.goalSel
	title := goalStyle(g.Goal.Status).Render(glyphGoal) + " " + stText.Render(g.Goal.Slug+"  "+g.Goal.Title())
	state, st := m.directorState(g)
	var bar, point, spend, share string
	if p, ok := lastPoint(g); ok {
		point = p.String()
		if p.Total > 0 {
			bar = meter(p.Passing/p.Total, cardBar, "▆", "░", stOK) + " " + point
		}
	} else if g.Goal.Measure != nil {
		point = "no measure yet"
	}
	if b := g.Goal.Budget.Total; b > 0 || g.Spend > 0 {
		spend = spendStyle(g).Render(action.Dollars(math.Round(g.Spend)) + "/" + action.Dollars(b))
	}
	if n, _, _, ok := m.goalShare(g.Goal.Slug); ok {
		run := m.goalRunning(g.Goal.Slug)
		dots := strings.Repeat("●", min(run, maxDots)) + strings.Repeat("○", min(max(n-run, 0), maxDots-min(run, maxDots)))
		if dots == "" {
			dots = "○"
		}
		share = stInfo.Render(dots) + stDim.Render(fmt.Sprintf(" %d/%d", run, n))
	}
	room := w - 2
	var meta string
	if bar == "" {
		bar = point
	}
	for _, parts := range [][]string{{bar, spend, share}, {point, spend, share}, {point, spend}, {spend}, nil} {
		var keep []string
		for _, p := range parts {
			if p != "" {
				keep = append(keep, p)
			}
		}
		keep = append(keep, st.Render(state))
		meta = strings.Join(keep, stDim.Render(" · "))
		if ansi.StringWidth(meta) <= room {
			break
		}
	}
	return []string{cardLine(title, w, sel), cardLine(meta, w, sel)}
}

// cardBar is how many cells a goal card's measure bar takes.
const cardBar = 10

// meter draws fraction f (clamped to 0..1) in n cells: full cells in st, the rest empty, muted.
func meter(f float64, n int, full, empty string, st lipgloss.Style) string {
	k := int(math.Round(min(max(f, 0), 1) * float64(n)))
	return st.Render(strings.Repeat(full, k)) + stDim.Render(strings.Repeat(empty, n-k))
}

// spendStyle colours a goal's spend: past its budget in the error colour, past its warning in the
// warning colour, else muted.
func spendStyle(g *GoalInfo) lipgloss.Style {
	b := g.Goal.Budget
	switch {
	case b.Total <= 0:
		return stDim
	case g.Spend >= b.Total:
		return stErrText
	case g.Spend >= warnAt(b)*b.Total:
		return stWarn
	}
	return stDim
}

// goalsHead is the Goals view's section heading: its title as a pill and its goal count.
func goalsHead(s goalGroup) string {
	return stPill.Render(" "+s.title+" ") + stDim.Render(fmt.Sprintf(" %d", len(s.goals)))
}

// goalsView renders the Goals view in h lines from row y0, w cells wide: the list of goal cards,
// and the selected goal's detail pane beside it (at NarrowWidth and wider) or under it.
func (m *Model) goalsView(w, h, y0 int) []string {
	if len(m.files.Goals) == 0 || len(m.goals()) == 0 {
		text := "  no goals yet: the planner writes one (rotor goal new, rotor goal shape)"
		if m.filter.Value() != "" {
			text = "  no goal matches the filter (esc clears it)"
		}
		return []string{"", stDim.Render(text)}
	}
	if w >= NarrowWidth {
		lw := listWidth(w)
		list := m.goalList(lw, h, y0, true)
		pane := m.goalPane(lw+paneGap, w-lw-paneGap, h, y0)
		divider := stBorder.Render("│") + " "
		out := make([]string, h)
		for i := range out {
			l := ""
			if i < len(list) {
				l = list[i]
			}
			out[i] = fit(l, lw) + divider + pane[i]
		}
		return out
	}
	body, _ := m.goalDetailLines(m.selectedGoal(), w)
	ph := min(max(len(body)+1, 7), max(h/2, 7))
	if ph >= h {
		ph = 0
	}
	list := m.goalList(w, h-ph, y0, false)
	for len(list) < h-ph {
		list = append(list, "")
	}
	if ph == 0 {
		return list
	}
	return append(list, m.goalPane(0, w, ph, y0+h-ph)...)
}

// goalList renders the Goals view's sections w cells wide in h lines from row y0, like the
// attention list: a listMargin, the section rails when rails is set, a card per goal.
func (m *Model) goalList(fullW, h, y0 int, rails bool) []string {
	w := fullW - listMargin
	var blocks []block
	for i, s := range m.goalGroups() {
		if i > 0 {
			blocks = append(blocks, block{lines: []string{""}})
		}
		first := len(blocks)
		blocks = append(blocks, block{lines: []string{goalsHead(s)}})
		for _, g := range s.goals {
			card := []hit{{x0: 0, x1: w, t: target{kind: hitGoal, key: g.Goal.Slug}}}
			blocks = append(blocks, block{lines: append(m.goalCard(g, w), ""), sel: g.Goal.Slug == m.goalSel, hits: [][]hit{card, card}})
		}
		if last := &blocks[len(blocks)-1]; last.endsBlank() {
			last.lines = last.lines[:len(last.lines)-1]
		}
		if rails {
			railBlocks(blocks[first:], s.rail.Render(rail))
		}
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

// goalPane renders the selected goal's detail pane w cells wide in exactly h lines from row y0,
// column x0: its title rule, then its body (goalDetailLines). It records the body's hits and text
// region.
func (m *Model) goalPane(x0, w, h, y0 int) []string {
	g := m.selectedGoal()
	head := ""
	if g != nil {
		left := ansi.Truncate("─ "+g.Goal.Slug+"  "+g.Goal.Title()+" ", max(w-1, 0), "… ")
		head = stPaneTitle.Render(left) + stDim.Render(strings.Repeat("─", max(w-ansi.StringWidth(left), 0)))
	}
	body := h - 1
	info, hits := m.goalDetailLines(g, w)
	key := m.goalKey()
	m.addRegion(regionDetail, textRegion{x0: x0, y0: y0 + 1, w: w, h: min(len(info), body), lines: info, key: key})
	info = m.highlight(regionDetail, key, info)
	lines := make([]string, body)
	for i := range lines {
		lines[i] = fit("", w)
		if i < len(info) {
			lines[i] = fit(info[i], w)
		}
	}
	m.addLineHits(hits[:min(len(hits), body)], x0, y0+1, w)
	if scr := m.tickScreen(g, w, body/2); len(scr) > 0 {
		copy(lines[body-len(scr):], scr)
	}
	return append([]string{fit(head, w)}, lines...)
}

// tickScreen is the running tick's screen (s) at the foot of the Goals view's pane, w cells wide
// and at most h lines: a rule naming the tick, then the screen's last lines. It is nil when s is
// off or goal g has no running tick.
func (m *Model) tickScreen(g *GoalInfo, w, h int) []string {
	if !m.showScreen || h < 2 || !m.tickRunning(g) {
		return nil
	}
	title := fmt.Sprintf("─ tick %d screen ", g.Tick.N)
	out := []string{stPaneTitle.Render(title) + stDim.Render(strings.Repeat("─", max(w-ansi.StringWidth(title), 0)))}
	scr := m.screenLines()
	scr = scr[max(len(scr)-(h-1), 0):]
	for _, l := range scr {
		out = append(out, fit(l, w))
	}
	return out
}

// goalKey names the Goals view's detail pane content, for its text region.
func (m *Model) goalKey() string {
	return fmt.Sprintf("goal %s %d %v", m.goalSel, m.tickSel, m.tickOpen)
}

// goalDetailLines is the Goals view's detail pane body for goal g, w cells wide, with each line's
// hits (x relative to the pane): the status line (status, phase, the director's state and why its
// next tick waits), the callout, the measure (sparkline, point and bar), the spend against the
// budget with its warn and hard marks, the workers, the goal's jobs by status, and its tick
// timeline (ticks.go) with the selected tick expanded under it when tickOpen (tab).
func (m *Model) goalDetailLines(g *GoalInfo, w int) ([]string, [][]hit) {
	var lines []string
	var hits [][]hit
	add := func(l string, h []hit) {
		if h != nil {
			lines, hits = append(lines, l), append(hits, h)
			return
		}
		for _, wl := range wrapHanging(l, w) {
			lines, hits = append(lines, wl), append(hits, nil)
		}
	}
	if g == nil {
		return nil, nil
	}
	gl := g.Goal
	add(m.goalStatusLine(g), nil)
	if c, ok := m.goalCallout(g); ok {
		add("", nil)
		cl, ch := calloutLines(c, w)
		lines, hits = append(lines, cl...), append(hits, ch...)
	}
	add("", nil)
	if gl.Measure != nil {
		add(m.measureLine(g, w), nil)
	}
	add(m.spendLine(g, w), nil)
	if l := m.workersLine(g); l != "" {
		add(l, nil)
	}
	add("", nil)
	add(m.goalJobsLine(gl.Slug), nil)
	add("", nil)
	tl, th := m.tickLines(g, w)
	lines, hits = append(lines, tl...), append(hits, th...)
	if t, ok := m.selectedTick(g); ok && m.tickOpen {
		add("", nil)
		for _, l := range m.tickDetail(g, t, w) {
			lines, hits = append(lines, l), append(hits, nil)
		}
	}
	return lines, hits
}

// goalStatusLine is goal g's state on one line: its status (and hold), the director's current
// phase (its last tick's), what the director is doing, and why its next tick waits.
func (m *Model) goalStatusLine(g *GoalInfo) string {
	gl := g.Goal
	parts := []string{goalStyle(gl.Status).Render(glyphGoal + " " + goalStatusText(gl))}
	if ph := goalPhase(g); ph != "" {
		parts = append(parts, "phase: "+ph)
	}
	state, st := m.directorState(g)
	if gl.Status == goal.Active || m.tickState(g).State == director.TickRunning {
		parts = append(parts, "director "+st.Render(state))
	}
	if w, ok := m.goalWait(gl.Slug); ok && gl.Status == goal.Active {
		parts = append(parts, stDim.Render(w.Reason))
	}
	return strings.Join(parts, stDim.Render(" · "))
}

// goalPhase is the director's current phase: the phase its newest collected tick reported.
func goalPhase(g *GoalInfo) string {
	for _, t := range g.Ticks {
		if t.Phase != "" {
			return firstLine(t.Phase)
		}
	}
	return ""
}

// sparkRunes draw a sparkline, lowest first; sparkPoints is how many points it shows at most.
const (
	sparkRunes  = "▁▂▃▄▅▆▇█"
	sparkPoints = 16
)

// sparkline draws the last sparkPoints usable points of pts by director.Score: a passing/total
// measure on 0..1, a bare number between its lowest and highest.
func sparkline(pts []goal.Point) string {
	var vals []float64
	ratio := true
	for _, p := range pts {
		if p.Err == "" {
			vals = append(vals, director.Score(p))
			ratio = ratio && p.Total > 0
		}
	}
	vals = vals[max(len(vals)-sparkPoints, 0):]
	if len(vals) == 0 {
		return ""
	}
	lo, hi := 0.0, 1.0
	if !ratio {
		lo, hi = slices.Min(vals), slices.Max(vals)
	}
	runes := []rune(sparkRunes)
	var b strings.Builder
	for _, v := range vals {
		i := len(runes) / 2
		if hi > lo {
			i = int(math.Round((min(max(v, lo), hi) - lo) / (hi - lo) * float64(len(runes)-1)))
		}
		b.WriteRune(runes[i])
	}
	return b.String()
}

// detailBar is the most cells a detail pane's bar takes; it shrinks to leave its line's text room.
const detailBar = 30

// barWidth is how wide a bar is in a pane w cells wide beside text cells of text.
func barWidth(w, text int) int { return min(detailBar, max(w-labelW-text-6, 0)) }

// measureLine is the goal's measure: its sparkline, last point and, for a passing/total measure,
// a bar and percentage.
func (m *Model) measureLine(g *GoalInfo, w int) string {
	p, ok := lastPoint(g)
	if !ok {
		return label("Measure") + stDim.Render("none yet ("+g.Goal.Measure.Command+")")
	}
	spark := sparkline(g.Measures)
	out := label("Measure") + stInfo.Render(spark) + "  " + p.String()
	if p.Total == 0 {
		return out
	}
	out += " passing"
	pct := fmt.Sprintf("%3.0f%%", 100*p.Passing/p.Total)
	if n := barWidth(w, ansi.StringWidth(spark+"  "+p.String()+" passing")+len(pct)+1); n >= 5 {
		out += "  " + meter(p.Passing/p.Total, n, "█", "░", stOK) + " " + pct
	}
	return out
}

// spendLine is the goal's spend against its budget: "$111 of $350", a bar to the budget with the
// warning mark │ at budget.warn and the hard mark │ at its end, and the percentage spent.
func (m *Model) spendLine(g *GoalInfo, w int) string {
	if g.SpendErr != "" {
		return label("Spend") + stErrText.Render("unknown: "+firstLine(g.SpendErr))
	}
	b := g.Goal.Budget
	text := action.Dollars(math.Round(g.Spend*100)/100) + " of " + action.Dollars(b.Total)
	if b.Total <= 0 {
		return label("Spend") + text + stDim.Render(" (no budget)")
	}
	f := g.Spend / b.Total
	pct := fmt.Sprintf("%3.0f%%", 100*f)
	out := label("Spend") + spendStyle(g).Render(text)
	if n := barWidth(w, ansi.StringWidth(text)+len(pct)+1); n >= 5 {
		out += "  " + spendBar(f, warnAt(b), n, spendStyle(g)) + " " + pct
	}
	return out
}

// spendBar draws spend fraction f of a budget in n cells and the hard mark after them: full cells
// to f in st, the rest dotted, and the warning mark │ in the cell at fraction warn.
func spendBar(f, warn float64, n int, st lipgloss.Style) string {
	k := int(math.Round(min(max(f, 0), 1) * float64(n)))
	wc := min(int(math.Round(warn*float64(n))), n-1)
	var b strings.Builder
	for i := range n {
		switch {
		case i == wc:
			b.WriteString(stHeld.Render("│"))
		case i < k:
			b.WriteString(st.Render("█"))
		default:
			b.WriteString(stDim.Render("·"))
		}
	}
	b.WriteString(stErrText.Render("│"))
	return b.String()
}

// workersLine is the goal's workers against its share of max_workers: "2 of a share of 2 (weight
// 2 of 4, 4 workers) · 1 on a borrowed slot"; "" for a goal that doesn't share.
func (m *Model) workersLine(g *GoalInfo) string {
	share, weight, total, ok := m.goalShare(g.Goal.Slug)
	if !ok {
		return ""
	}
	run := m.goalRunning(g.Goal.Slug)
	s := fmt.Sprintf("%d running, share %d of %d (weight %d of %d)", run, share, m.opts.Config.MaxWorkers, weight, total)
	if b := run - share; b > 0 {
		s += fmt.Sprintf(" · %d on borrowed slot%s", b, plural(b))
	}
	return label("Workers") + s
}

// goalJobsLine lists goal slug's jobs by status: each running, waiting or failed job by its
// serial and status, then counts of its drafts and done jobs.
func (m *Model) goalJobsLine(slug string) string {
	jobs := m.goalJobs(slug)
	if len(jobs) == 0 {
		return label("Jobs") + stDim.Render("none yet")
	}
	var items []string
	var drafts, done int
	for _, f := range jobs {
		switch f.Status {
		case ticket.Draft:
			drafts++
		case ticket.Done, ticket.Superseded:
			done++
		default:
			glyph, st := statusGlyph(f.Status)
			if f.Status == ticket.Ready {
				glyph, st = glyphBlocked, stDim
			}
			items = append(items, st.Render(glyph)+" "+f.ID()+" "+stDim.Render(strings.ReplaceAll(string(f.Status), "-", " ")))
		}
	}
	if drafts > 0 {
		items = append(items, stDim.Render(fmt.Sprintf("%d draft%s", drafts, plural(drafts))))
	}
	if done > 0 {
		items = append(items, stOK.Render(glyphDone)+fmt.Sprintf(" %d done", done))
	}
	return label("Jobs") + strings.Join(items, stDim.Render(" · "))
}

// goalsPart is the header's goals part: how many goals are open (active, held or confirm) and
// their spend against their budgets, "2 goals · $212/$450"; in the warning colour when one needs
// you. ok is false when no goal is open.
func (m *Model) goalsPart() (string, bool) {
	var n int
	var spend, budget float64
	needs := false
	for i := range m.files.Goals {
		g := &m.files.Goals[i]
		if !g.Goal.Status.Shared() {
			continue
		}
		n++
		spend += g.Spend
		budget += g.Goal.Budget.Total
		if _, ok := m.goalCallout(g); ok {
			needs = true
		}
	}
	if n == 0 {
		return "", false
	}
	st := stDim
	if needs {
		st = stBlocker
	}
	return st.Render(fmt.Sprintf("%d goal%s · %s/%s", n, plural(n), action.Dollars(math.Round(spend)), action.Dollars(math.Round(budget)))), true
}

// goalsNavHints are the Goals view's footer keys after the selected goal's actions.
var goalsNavHints = []string{"↑↓ select", "tab tick", "/ filter", "esc back", "? keys", "q quit"}

// goalHelp is the help overlay's Goal group: the Goals view's keys.
var goalHelp = []string{"g g goals", "↑↓ select goal", "tab expand tick", "[ older tick", "] newer tick",
	"n note", "p pause/resume", "a accept", "r reopen", "b budget", "l transcript", "c fork tick", "s tick screen", "J goal's jobs", "esc back"}

// goalsKey handles a key in the Goals view. ok is false for the keys it leaves to the board (quit,
// help, filter, mouse); every other board key is swallowed, since no job is selected here.
func (m *Model) goalsKey(key string) (cmd tea.Cmd, ok bool) {
	switch key {
	case "q", "ctrl+c", "?", "/", "M":
		return nil, false
	case "j", "down":
		m.moveGoal(1)
	case "k", "up":
		m.moveGoal(-1)
	case "tab":
		m.tickOpen = !m.tickOpen
	case "[":
		m.moveTick(1)
	case "]":
		m.moveTick(-1)
	case "esc":
		if m.filter.Value() != "" {
			m.filter.SetValue("")
			m.fixGoalSel()
			break
		}
		m.closeGoals()
		return m.readSelected(), true
	default:
		if cmd, ok := m.goalAction(key); ok {
			return cmd, true
		}
	}
	return nil, true
}
