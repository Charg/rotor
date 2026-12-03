// Package tui is rotor's board: a Bubble Tea view of a project's tickets with the live state of
// their agents.
//
// The Model is pure state: everything it learns arrives as a message, so tests drive it with
// Update and render View without a terminal. What feeds it lives outside, as Loops that Run starts
// next to the program and that post messages with send:
//
//   - FilesMsg: the ticket files, event log and verdicts, reloaded whole (WatchFiles).
//   - CoreMsg: one event from the core subscription (WatchCore).
//   - NoticeMsg: a one-line status for the footer, from any loop.
//   - ReconcileMsg: a reconcile pass, from the reconciler's Loop (Reconcile) when this board holds
//     the lock.
//
// Action keys (actions.go) run the same internal/action functions as the `rotor ticket` commands;
// the ones that change a ticket are refused on a ReadOnly board.
package tui

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// FilesMsg carries a fresh read of the board's files. Err is set when the tickets couldn't be
// listed at all; the board then keeps what it had.
type FilesMsg struct {
	Files Files
	Err   error
}

// CoreMsg carries one event from the core subscription, as hc.Stream delivers it.
type CoreMsg struct {
	Event hc.Event
}

// NoticeMsg sets the footer's status line. An Err is shown as an error; an empty notice clears it.
type NoticeMsg struct {
	Text string
	Err  error
}

// screenMsg is a terminal.read of a worker's screen.
type screenMsg struct {
	addr string
	text string
	err  error
}

type tickMsg time.Time

// TickInterval is how often the board refreshes ages and the selected worker's screen.
const TickInterval = 2 * time.Second

// Options configure a Model.
type Options struct {
	Project     string
	Root        string
	MaxAttempts int
	// ReadOnly is set when another process holds the board lock: this one only watches.
	ReadOnly bool
	// Reconciling is set when this board hosts the reconciler: it shows the last pass.
	Reconciling bool
	// API reads worker screens; nil means there is no core to talk to.
	API hc.API
	// CoreErr is shown when API is nil.
	CoreErr error
	// Config is the project's config: the merge key accepts review tickets by its merge_policy.
	Config config.Config
	// App is the desktop app the focus key shows workers in; nil means headless.
	App app.App
	// Attach, if set, replaces running `hc attach` when focusing a worker with no app (tests).
	Attach func(addr string) tea.Cmd
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

type coreState int

const (
	coreConnecting coreState = iota
	coreUp
	coreDown
)

// screenLines is how many of the worker's last screen lines the detail pane keeps.
const screenLines = 12

// Model is the board's state. Use New; the zero value is not usable.
type Model struct {
	opts Options
	now  time.Time

	width, height int

	files    Files
	loaded   bool
	filesErr error

	mirror  hc.Mirror
	core    coreState
	coreErr error

	screens map[string]screen
	reading map[string]bool

	// sel is the selected row: a ticket, or a feature's header (featureRow) in column selCol.
	sel        ticket.ID
	selCol     ticket.Status
	showDetail bool
	showDrafts bool
	showDone   bool

	filter    textinput.Model
	filtering bool

	notice    string
	noticeErr bool

	recon *reconcile.Pass

	// mode is the open form, if any, and target the ticket it is about.
	mode      mode
	target    ticket.ID
	answer    textarea.Model
	answerErr string
	confirm   confirmation
	logOff    int
}

type screen struct {
	text string
	err  error
}

// New returns a board with no tickets loaded yet.
func New(opts Options) *Model {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	ti := textinput.New()
	ti.Prompt = "/"
	ti.Placeholder = "filter by id, title or feature"
	m := &Model{
		opts:       opts,
		now:        opts.Now(),
		screens:    map[string]screen{},
		reading:    map[string]bool{},
		showDetail: true,
		filter:     ti,
		answer:     newAnswerForm(),
	}
	if opts.API == nil {
		m.core, m.coreErr = coreDown, opts.CoreErr
	}
	return m
}

// Init starts the clock.
func (m *Model) Init() tea.Cmd { return tick() }

func tick() tea.Cmd {
	return tea.Tick(TickInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Update applies one message.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.filter.SetWidth(max(msg.Width-4, 10))
		m.sizeAnswer()
	case FilesMsg:
		if msg.Err != nil {
			m.filesErr = msg.Err
			return m, nil
		}
		m.files, m.loaded, m.filesErr = msg.Files, true, nil
		m.fixSelection()
		return m, m.readSelected()
	case CoreMsg:
		return m, m.applyCore(msg.Event)
	case screenMsg:
		delete(m.reading, msg.addr)
		m.screens[msg.addr] = screen{text: msg.text, err: msg.err}
	case ReconcileMsg:
		p := msg.Pass
		m.recon = &p
	case NoticeMsg:
		m.notice, m.noticeErr = msg.Text, msg.Err != nil
		if msg.Err != nil {
			m.notice = msg.Err.Error()
		}
	case tickMsg:
		m.now = m.opts.Now()
		var read tea.Cmd
		if t, ok := m.selectedWorker(); ok && t.LiveState().Phase == hc.PhaseWorking {
			read = m.readScreen(t.Address)
		}
		return m, tea.Batch(tick(), read)
	case attachMsg:
		return m, m.attach(msg.addr)
	case mergeMsg:
		m.confirmMerge(msg.plan)
	case tea.KeyPressMsg:
		if m.mode != modeBoard {
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m.modalKey(msg)
		}
		return m.handleKey(msg)
	default:
		if m.mode == modeAnswer {
			var cmd tea.Cmd
			m.answer, cmd = m.answer.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m *Model) applyCore(ev hc.Event) tea.Cmd {
	switch ev.Kind {
	case hc.EventSnapshot:
		m.mirror.Apply(ev)
		m.core, m.coreErr = coreUp, nil
		return m.readSelected()
	case hc.EventDisconnected:
		// The mirror is stale until the next snapshot; don't show it as live.
		m.mirror = hc.Mirror{}
		m.core, m.coreErr = coreDown, ev.Err
		return nil
	case hc.EventHeartbeat:
		return nil
	}
	if !m.mirror.Apply(ev) {
		return nil
	}
	if t, ok := m.selectedWorker(); ok && t.Address == ev.Terminal {
		return m.readScreen(t.Address)
	}
	return nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.filtering {
		switch key {
		case "esc":
			m.filtering = false
			m.filter.Blur()
			m.filter.SetValue("")
		case "enter":
			m.filtering = false
			m.filter.Blur()
		default:
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(msg)
			m.fixSelection()
			return m, cmd
		}
		m.fixSelection()
		return m, m.readSelected()
	}
	if cmd, ok := m.actionKey(key); ok {
		return m, cmd
	}
	before := m.sel
	switch key {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "/":
		m.filtering = true
		return m, m.filter.Focus()
	case "esc":
		m.filter.SetValue("")
		m.fixSelection()
	case "j", "down":
		m.moveRow(1)
	case "k", "up":
		m.moveRow(-1)
	case "right":
		m.moveCol(1)
	case "left":
		m.moveCol(-1)
	case "enter", "tab":
		m.showDetail = !m.showDetail
	case "b":
		m.showDrafts = !m.showDrafts
		m.fixSelection()
	case "d":
		m.showDone = !m.showDone
		m.fixSelection()
	}
	if m.sel != before || key == "enter" || key == "tab" {
		return m, m.readSelected()
	}
	return m, nil
}

// column is one status column as currently shown.
type column struct {
	status    ticket.Status
	tickets   []*ticket.Ticket
	collapsed bool
}

// columns returns the board's columns after the draft and done toggles and the filter.
func (m *Model) columns() []column {
	var out []column
	for _, s := range ticket.Statuses {
		if s == ticket.Draft && !m.showDrafts {
			continue
		}
		c := column{status: s, collapsed: s == ticket.Done && !m.showDone}
		for _, t := range m.tickets() {
			if t.Status == s && m.matches(t) {
				c.tickets = append(c.tickets, t)
			}
		}
		out = append(out, c)
	}
	return out
}

func (m *Model) tickets() []*ticket.Ticket {
	if m.files.Store == nil {
		return nil
	}
	return m.files.Store.Tickets
}

func (m *Model) matches(t *ticket.Ticket) bool {
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	if q == "" {
		return true
	}
	for _, s := range []string{t.ID.String(), t.Title, t.FeatureSlug, t.Slug, string(t.Status)} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// item is one row the cursor can visit: a feature's header in a column (id.Number 0, so no
// ticket's ID) or a ticket.
type item struct {
	id     ticket.ID
	status ticket.Status // the column the row is in
}

// header reports whether the item is a feature's header row.
func (it item) header() bool { return it.id.Number == 0 }

// featureRow is the ID that stands for feature n's header row.
func featureRow(n int) ticket.ID { return ticket.ID{Feature: n} }

// selectable returns the rows the cursor can visit, column by column: each feature's header,
// then its tickets.
func (m *Model) selectable() [][]item {
	var out [][]item
	for _, c := range m.columns() {
		if c.collapsed || len(c.tickets) == 0 {
			continue
		}
		var col []item
		feature := -1
		for _, t := range c.tickets {
			if t.ID.Feature != feature {
				feature = t.ID.Feature
				col = append(col, item{id: featureRow(feature), status: c.status})
			}
			col = append(col, item{id: t.ID, status: c.status})
		}
		out = append(out, col)
	}
	return out
}

// isSel reports whether it is the row under the cursor. A feature has a header in every column it
// has tickets in, so a header matches on its column too.
func (m *Model) isSel(it item) bool {
	return it.id == m.sel && (!it.header() || it.status == m.selCol)
}

func (m *Model) setSel(it item) { m.sel, m.selCol = it.id, it.status }

// position returns the selected row's column and row among selectable, or -1, -1.
func (m *Model) position(cols [][]item) (int, int) {
	for ci, c := range cols {
		for ri, it := range c {
			if m.isSel(it) {
				return ci, ri
			}
		}
	}
	return -1, -1
}

// fixSelection keeps the cursor on a visible row, falling back to the first ticket.
func (m *Model) fixSelection() {
	cols := m.selectable()
	if ci, _ := m.position(cols); ci >= 0 {
		return
	}
	if len(cols) == 0 {
		m.setSel(item{})
		return
	}
	// A column starts with a header; its first ticket follows.
	m.setSel(cols[0][min(1, len(cols[0])-1)])
}

// moveRow moves within a column, running on into the next or previous column at its ends.
func (m *Model) moveRow(d int) {
	cols := m.selectable()
	ci, ri := m.position(cols)
	if ci < 0 {
		m.fixSelection()
		return
	}
	ri += d
	switch {
	case ri < 0 && ci > 0:
		ci--
		ri = len(cols[ci]) - 1
	case ri >= len(cols[ci]) && ci < len(cols)-1:
		ci++
		ri = 0
	}
	ri = min(max(ri, 0), len(cols[ci])-1)
	m.setSel(cols[ci][ri])
}

// moveCol moves to the neighbouring column, keeping the row where it can.
func (m *Model) moveCol(d int) {
	cols := m.selectable()
	ci, ri := m.position(cols)
	if ci < 0 {
		m.fixSelection()
		return
	}
	ci = min(max(ci+d, 0), len(cols)-1)
	ri = min(ri, len(cols[ci])-1)
	m.setSel(cols[ci][ri])
}

// selectedFeature returns the feature whose header row is under the cursor.
func (m *Model) selectedFeature() (int, bool) {
	if m.sel.Number != 0 || m.sel.Feature == 0 {
		return 0, false
	}
	ci, _ := m.position(m.selectable())
	return m.sel.Feature, ci >= 0
}

// selected returns the ticket under the cursor.
func (m *Model) selected() *ticket.Ticket {
	if m.files.Store == nil {
		return nil
	}
	t := m.files.Store.Get(m.sel)
	if t == nil || !m.matches(t) {
		return nil
	}
	return t
}

func (m *Model) selectedWorker() (hc.Terminal, bool) {
	t := m.selected()
	if t == nil {
		return hc.Terminal{}, false
	}
	return m.worker(t)
}

// worker finds t's worker terminal: one labelled with its ticket that isn't a grader, else the
// terminal at t.Worker. Among several it prefers t.Worker, then a live one, then the newest.
func (m *Model) worker(t *ticket.Ticket) (hc.Terminal, bool) {
	return m.terminalFor(t, func(term hc.Terminal) bool { return term.Label(hc.LabelRole) != hc.RoleGrader }, true)
}

// grader finds t's grader terminal, if one is running or finished but not yet removed.
func (m *Model) grader(t *ticket.Ticket) (hc.Terminal, bool) {
	return m.terminalFor(t, func(term hc.Terminal) bool { return term.Label(hc.LabelRole) == hc.RoleGrader }, false)
}

func (m *Model) terminalFor(t *ticket.Ticket, keep func(hc.Terminal) bool, byAddress bool) (hc.Terminal, bool) {
	var cands []hc.Terminal
	id := t.ID.String()
	for _, term := range m.mirror.Terminals {
		if term.Label(hc.LabelTicket) == id && keep(term) {
			cands = append(cands, term)
		}
	}
	if len(cands) == 0 && byAddress && t.Worker != "" {
		if term, ok := m.mirror.Terminals[t.Worker]; ok && keep(term) {
			return term, true
		}
	}
	if len(cands) == 0 {
		return hc.Terminal{}, false
	}
	rank := func(term hc.Terminal) int {
		r := 0
		if byAddress && term.Address == t.Worker {
			r += 2
		}
		if term.Live() {
			r++
		}
		return r
	}
	return slices.MaxFunc(cands, func(a, b hc.Terminal) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		if d := cmp.Compare(a.CreatedMS, b.CreatedMS); d != 0 {
			return d
		}
		return strings.Compare(a.Address, b.Address)
	}), true
}

// readSelected reads the selected worker's screen for the detail pane.
func (m *Model) readSelected() tea.Cmd {
	if t, ok := m.selectedWorker(); ok {
		return m.readScreen(t.Address)
	}
	return nil
}

func (m *Model) readScreen(addr string) tea.Cmd {
	if !m.showDetail || m.opts.API == nil || m.core != coreUp || m.reading[addr] {
		return nil
	}
	m.reading[addr] = true
	api := m.opts.API
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r, err := api.Read(ctx, addr, 0)
		return screenMsg{addr: addr, text: r.Text, err: err}
	}
}
