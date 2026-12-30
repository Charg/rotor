package tui

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// FilesMsg carries a fresh read of the board's files. Err is set when the tickets couldn't be
// listed at all; the board then keeps what it had.
type FilesMsg struct {
	Files board.Files
	Err   error
}

// CoreMsg carries one event from the core subscription, as hc.Stream delivers it.
type CoreMsg struct {
	Event hc.Event
}

// NoticeMsg sets the status bar's notice. An Err is shown as an error; an empty notice clears it.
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
	Project string
	// Version is rotor's version, shown dim at the status bar's right so an old build is visible.
	Version string
	// Latest is the latest rotor release in doctor's release cache (doctor.CachedRotor), "" when
	// none is cached. When it is newer than Version the status bar shows "0.5.0 → 0.6.0". The
	// board never looks it up itself.
	Latest string
	// Data is the project's data directory: its jobs and rotor's state.
	Data        string
	MaxAttempts int
	// ReadOnly is set when another process holds the board lock: this one only watches.
	ReadOnly bool
	// Reconciling is set when this board hosts the reconciler: it shows the last pass.
	Reconciling bool
	// API reads worker screens; nil means there is no core to talk to.
	API hc.API
	// CoreErr is shown when API is nil.
	CoreErr error
	// Config is the project's config: the merge key accepts merging jobs by its merge_policy.
	Config config.Config
	// App is the desktop app the focus key shows workers in; nil means headless.
	App app.App
	// Dispatcher reaps jobs for the reap key. A board that holds the lock has one; nil refuses
	// the key.
	Dispatcher *dispatch.Dispatcher
	// Opener opens a PR in the browser (o); nil means there is none.
	Opener action.Opener
	// Attach, if set, replaces running `hc attach` when focusing a worker with no app (tests).
	Attach func(addr string) tea.Cmd
	// Edit, if set, replaces running $EDITOR on a file, such as a spike's report (tests).
	Edit func(path string) tea.Cmd
	// Page, if set, replaces running $PAGER on text, such as a tick's transcript (tests).
	Page func(title, text string) tea.Cmd
	// Transcript finds a Claude Code session's transcript (cost.Find when nil): a tick's for l
	// and c in the Goals view.
	Transcript func(id string) (string, error)
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Theme colours the board; the zero Theme means the default (catppuccin). An automatic theme
	// follows the terminal's background.
	Theme Theme
	// Clipboard is the local clipboard a copy writes beside OSC 52 (SystemClipboard); nil means
	// OSC 52 only.
	Clipboard Clipboard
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

	files    board.Files
	loaded   bool
	filesErr error

	mirror  hc.Mirror
	core    coreState
	coreErr error

	screens map[string]screen
	reading map[string]bool

	// sel is the selected card: a job (its ticket.JobID), or in the inbox view a concern.
	sel        ticket.ID
	showDetail bool
	// expanded shows the detail pane's PR refs, every ticket and the full event list (tab).
	expanded bool
	// showScreen shows the selected worker's screen beside the detail pane (s).
	showScreen bool
	// kanban shows the status columns in place of the attention list (v); showDrafts shows the
	// kanban's draft column (b). The attention list always shows drafts.
	kanban     bool
	showDrafts bool
	showDone   bool

	// inboxOpen shows the inbox view in place of the board; boardSel is the board's selection
	// to return to.
	inboxOpen bool
	boardSel  ticket.ID

	// goalsOpen shows the Goals view (g g, goals.go) in place of the board, its cursor on goal
	// goalSel (a slug) and its timeline on tick tickSel (0: the newest). It keeps the board's
	// selection in boardSel, as the inbox view does.
	goalsOpen bool
	goalSel   string
	tickSel   int
	// tickOpen expands the timeline's selected tick (tab in the Goals view, ticks.go).
	tickOpen bool
	// goalTarget is the goal a goal form (note, reopen, budget) is for.
	goalTarget string
	// goalFilter limits the job list to one goal's jobs (J in the Goals view); esc clears it.
	goalFilter string

	// helpOpen shows the help overlay, which lists every board key, in place of the board.
	helpOpen bool

	filter    textinput.Model
	filtering bool

	notice    string
	noticeErr bool

	recon *reconcile.Pass
	// running is the action the reconciler is executing, if any.
	running *reconcile.Action

	// viewing is the job the job view shows (its serial), 0 on the board; viewIdx is the
	// entry selected in it: 0 the spec, i the i-th ticket. vp scrolls the selected entry.
	viewing int
	viewIdx int
	vp      viewport.Model

	// md renders markdown for the job view; light is set on a light terminal background.
	md    markdown
	light bool

	// hits are what the last Render drew where, for the mouse; mouseOff releases the mouse so
	// the terminal can select text.
	hits     []hit
	mouseOff bool

	// pick is the text selection in the right-hand pane, press0 the last press that started
	// one (double and triple clicks), and regions the text regions the last Render drew
	// (select.go).
	pick    selection
	press0  lastPress
	regions map[selRegion]textRegion

	// mode is the open form, if any, and target the job it is about.
	mode      mode
	target    ticket.ID
	answer    textarea.Model
	answerErr string
	confirm   confirmation
	logOff    int

	// goPending is set after g, waiting for the key naming the terminal to jump to; goSeq numbers
	// g presses so a stale timeout doesn't cancel a later one.
	goPending bool
	goSeq     int

	// shaping holds the jobs (by serial) whose B is still opening their shaping session, so a
	// second B doesn't start a second one.
	shaping map[int]bool
}

type screen struct {
	text string
	err  error
}

// New returns a board with no jobs loaded yet.
func New(opts Options) *Model {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Theme.Name == "" {
		opts.Theme = themes[DefaultTheme]
	}
	ti := textinput.New()
	ti.Prompt = "/"
	ti.Placeholder = "filter by id, title or job"
	m := &Model{
		opts:       opts,
		now:        opts.Now(),
		screens:    map[string]screen{},
		reading:    map[string]bool{},
		showDetail: true,
		filter:     ti,
		answer:     newAnswerForm(),
		vp:         viewport.New(),
	}
	if opts.API == nil {
		m.core, m.coreErr = coreDown, opts.CoreErr
	}
	m.setTheme()
	return m
}

// setTheme builds the board's styles from its theme, for the terminal's background.
func (m *Model) setTheme() { applyTheme(m.opts.Theme.For(m.light)) }

// Init starts the clock and asks the terminal for its background colour, which picks the
// markdown style and an automatic theme's palette (dark until it answers).
func (m *Model) Init() tea.Cmd { return tea.Batch(tick(), tea.RequestBackgroundColor) }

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
		m.fixView()
		return m, m.readSelected()
	case CoreMsg:
		return m, m.applyCore(msg.Event)
	case pagedMsg:
		return m, m.page(msg)
	case screenMsg:
		delete(m.reading, msg.addr)
		m.screens[msg.addr] = screen{text: msg.text, err: msg.err}
	case ReconcileMsg:
		p := msg.Pass
		m.recon = &p
	case ProgressMsg:
		m.running = nil
		if msg.Running {
			a := msg.Action
			m.running = &a
		}
	case tea.BackgroundColorMsg:
		m.light = !msg.IsDark()
		m.setTheme()
	case tea.MouseClickMsg:
		return m.press(msg)
	case tea.MouseMotionMsg:
		return m.drag(msg)
	case tea.MouseReleaseMsg:
		return m.release(msg)
	case tea.MouseWheelMsg:
		return m.wheel(msg)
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
		return m, m.attach(msg.addr, msg.what)
	case shapedMsg:
		delete(m.shaping, msg.serial)
		return m.Update(msg.msg)
	case goTimeoutMsg:
		if msg.seq == m.goSeq {
			m.goPending = false
		}
	case mergeMsg:
		m.confirmMerge(msg.plan)
	case reapMsg:
		m.confirmReap(msg)
	case tea.KeyPressMsg:
		if m.mode != modeBoard {
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m.modalKey(msg)
		}
		return m.handleKey(msg)
	default:
		if m.mode == modeAnswer || m.mode == modeWaive || m.mode == modeTell || m.mode == modeCloseAll || isGoalForm(m.mode) {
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
	if key == "esc" && m.pick.region != 0 {
		// esc drops a text selection before it does anything else.
		m.clearSelection()
		return m, nil
	}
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
	if m.helpOpen {
		switch key {
		case "?", "esc":
			m.helpOpen = false
		case "q", "ctrl+c":
			m.helpOpen = false
			return m.handleKey(msg)
		}
		return m, nil
	}
	if m.viewing != 0 {
		if cmd, ok := m.viewKey(key); ok {
			return m, cmd
		}
	} else if cmd, ok := m.goKey(key); ok {
		return m, cmd
	}
	if m.goalsOpen {
		if cmd, ok := m.goalsKey(key); ok {
			return m, cmd
		}
	}
	if cmd, ok := m.actionKey(key); ok {
		return m, cmd
	}
	before := m.sel
	switch key {
	case "q":
		if m.running != nil {
			// Quitting cancels the action: it rolls back, but the work it started is lost.
			m.ask(actionName(*m.running)+" is in progress; quit anyway?", tea.Quit)
			return m, nil
		}
		return m, tea.Quit
	case "ctrl+c":
		return m, tea.Quit
	case "/":
		m.filtering = true
		return m, m.filter.Focus()
	case "?":
		m.helpOpen = true
	case "esc":
		if m.inboxOpen && m.filter.Value() == "" {
			m.closeInbox()
			break
		}
		if m.filter.Value() == "" {
			m.goalFilter = ""
		}
		m.filter.SetValue("")
		m.fixSelection()
	case "i":
		switch {
		case m.inboxOpen:
			m.closeInbox()
		case len(m.openConcerns()) == 0:
			m.notice, m.noticeErr = "no open concerns", false
		default:
			m.openInbox()
		}
	case "j", "down":
		m.moveRow(1)
	case "k", "up":
		m.moveRow(-1)
	case "right":
		if m.kanban {
			m.moveCol(1)
		}
	case "left":
		if m.kanban {
			m.moveCol(-1)
		}
	case "v":
		m.kanban = !m.kanban
		m.fixSelection()
	case "enter":
		m.openView()
	case "tab":
		// The detail pane, then expanded, then hidden.
		switch {
		case !m.showDetail:
			m.showDetail = true
		case !m.expanded:
			m.expanded = true
		default:
			m.showDetail, m.expanded = false, false
		}
	case "s":
		m.showScreen = !m.showScreen
	case "M":
		m.mouseOff = !m.mouseOff
	case "b":
		m.showDrafts = !m.showDrafts
		m.fixSelection()
	case "d":
		m.showDone = !m.showDone
		m.fixSelection()
	}
	if m.sel != before || key == "tab" || key == "s" {
		return m, m.readSelected()
	}
	return m, nil
}

// column is one status column as currently shown: the jobs in that status.
type column struct {
	status    ticket.Status
	cards     []*job.Job
	collapsed bool
}

// title is the column's heading.
func (c column) title() string { return strings.ToUpper(string(c.status)) }

// size is how many cards the column holds.
func (c column) size() int { return len(c.cards) }

// cardless reports whether the column shows no cards: it is empty or collapsed. The board draws
// a run of these as one strip.
func (c column) cardless() bool { return c.collapsed || len(c.cards) == 0 }

// ids are the selection keys of the column's cards, in order.
func (c column) ids() []ticket.ID {
	var out []ticket.ID
	for _, f := range c.cards {
		out = append(out, cardID(f))
	}
	return out
}

// cardID is a job card's selection key: the job's ticket.JobID.
func cardID(f *job.Job) ticket.ID { return ticket.JobID(f.Serial) }

// cards returns every job card on the board, by serial. The concern inbox has no card of its
// own: its open concerns are in the inbox view.
func (m *Model) cards() []*job.Job {
	out := slices.DeleteFunc(slices.Collect(maps.Values(m.files.Jobs)),
		func(f *job.Job) bool { return job.IsInbox(f) })
	slices.SortFunc(out, func(a, b *job.Job) int { return cmp.Compare(a.Serial, b.Serial) })
	return out
}

// columns returns the board's columns after the draft and done toggles and the filter.
func (m *Model) columns() []column {
	cards := m.cards()
	var out []column
	for _, s := range ticket.Statuses {
		if s == ticket.Draft && !m.showDrafts || s == ticket.Superseded {
			continue
		}
		c := column{status: s, collapsed: s == ticket.Done && !m.showDone}
		for _, f := range cards {
			// Superseded jobs show in Done.
			if (f.Status == s || s == ticket.Done && f.Status == ticket.Superseded) && m.matches(f) {
				c.cards = append(c.cards, f)
			}
		}
		out = append(out, c)
	}
	return out
}

// group is one section of the attention list: the jobs that need the same thing from a person.
type group struct {
	title     string
	cards     []*job.Job
	collapsed bool
	// done marks the Done section, whose heading toggles it (d).
	done bool
	// rail is the style of the rail along the section's rows, chosen by what the section means.
	rail *lipgloss.Style
	// goals are the goals with a goalCallout, at the top of Needs you (only there).
	goals []*board.GoalInfo
}

// ids are the selection keys of the section's cards, in order.
func (s group) ids() []ticket.ID {
	var out []ticket.ID
	for _, f := range s.cards {
		out = append(out, cardID(f))
	}
	return out
}

// sections returns the attention list's sections in order, after the done toggle and the filter:
// Needs you (every goal with a goalCallout, then every job with a jobCallout, whatever its
// status), Running, Queued, Drafts and Done. Empty sections are left out, except Needs you while
// the inbox has open concerns.
func (m *Model) sections() []group {
	needs := group{title: "Needs you", rail: &stRailWarn}
	running := group{title: "Running", rail: &stRailInfo}
	queued := group{title: "Queued", rail: &stRailMuted}
	drafts := group{title: "Drafts", rail: &stRailMuted}
	done := group{title: "Done", collapsed: !m.showDone, done: true, rail: &stRailMuted}
	for _, f := range m.cards() {
		if !m.matches(f) {
			continue
		}
		if _, ok := m.jobCallout(f); ok {
			needs.cards = append(needs.cards, f)
			continue
		}
		switch f.Status {
		case ticket.Ready:
			queued.cards = append(queued.cards, f)
		case ticket.Draft:
			drafts.cards = append(drafts.cards, f)
		case ticket.Done, ticket.Superseded:
			done.cards = append(done.cards, f)
		default:
			running.cards = append(running.cards, f)
		}
	}
	var out []group
	needs.goals = m.goalCalloutGoals()
	if len(needs.cards) > 0 || len(needs.goals) > 0 || len(m.openConcerns()) > 0 {
		out = append(out, needs)
	}
	for _, s := range []group{running, queued, drafts, done} {
		if len(s.cards) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// inbox returns the concern inbox, or nil.
func (m *Model) inbox() *job.Job {
	for _, f := range m.files.Jobs {
		if job.IsInbox(f) {
			return f
		}
	}
	return nil
}

// matchesConcern reports whether a concern passes the filter, on its id, title or raised_by.
func (m *Model) matchesConcern(t *ticket.Ticket) bool {
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	if q == "" {
		return true
	}
	for _, s := range []string{t.ID.String(), t.Title, t.RaisedBy} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// selectedConcern returns the open concern under the cursor in the inbox view.
func (m *Model) selectedConcern() *ticket.Ticket {
	if m.sel.IsJob() {
		return nil
	}
	for _, t := range m.shownConcerns() {
		if t.ID == m.sel {
			return t
		}
	}
	return nil
}

// shownConcerns are the open concerns the inbox view lists: those that pass the filter.
func (m *Model) shownConcerns() []*ticket.Ticket {
	return slices.DeleteFunc(m.openConcerns(), func(t *ticket.Ticket) bool { return !m.matchesConcern(t) })
}

// openInbox shows the inbox view, remembering the board's selection for when it closes.
func (m *Model) openInbox() {
	if m.inboxOpen {
		return
	}
	m.inboxOpen, m.boardSel = true, m.sel
	m.sel = ticket.ID{}
	m.fixSelection()
}

// closeInbox returns from the inbox view to the board, where its cursor was.
func (m *Model) closeInbox() {
	m.inboxOpen = false
	m.sel = m.boardSel
	m.fixSelection()
}

// matches reports whether a job passes the filter, on its id, title, slug or status or any of
// its tickets' titles.
func (m *Model) matches(f *job.Job) bool {
	if m.goalFilter != "" && f.Goal != m.goalFilter {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	if q == "" {
		return true
	}
	fields := []string{f.ID(), f.Title(), f.Slug, string(f.Status)}
	for _, t := range f.Tickets {
		fields = append(fields, t.Title)
	}
	for _, s := range fields {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// selectable returns the cards the cursor can visit, column by column (on the attention list,
// section by section): in the inbox view, its concerns as one column.
func (m *Model) selectable() [][]ticket.ID {
	if m.goalsOpen {
		// The Goals view's cursor is goalSel: no job is selected there.
		return nil
	}
	if m.inboxOpen {
		var ids []ticket.ID
		for _, t := range m.shownConcerns() {
			ids = append(ids, t.ID)
		}
		if len(ids) == 0 {
			return nil
		}
		return [][]ticket.ID{ids}
	}
	var out [][]ticket.ID
	if !m.kanban {
		for _, s := range m.sections() {
			if !s.collapsed && len(s.cards) > 0 {
				out = append(out, s.ids())
			}
		}
		return out
	}
	for _, c := range m.columns() {
		if c.cardless() {
			continue
		}
		out = append(out, c.ids())
	}
	return out
}

// position returns the selected card's column and row among selectable, or -1, -1.
func (m *Model) position(cols [][]ticket.ID) (int, int) {
	for ci, c := range cols {
		if ri := slices.Index(c, m.sel); ri >= 0 {
			return ci, ri
		}
	}
	return -1, -1
}

// fixSelection keeps the cursor on a visible card, falling back to the first one; in the Goals
// view, on a listed goal (fixGoalSel).
func (m *Model) fixSelection() {
	if m.goalsOpen {
		m.fixGoalSel()
	}
	cols := m.selectable()
	if ci, _ := m.position(cols); ci >= 0 {
		return
	}
	if len(cols) == 0 {
		m.sel = ticket.ID{}
		return
	}
	m.sel = cols[0][0]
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
	m.sel = cols[ci][ri]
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
	m.sel = cols[ci][ri]
}

// selectedJob returns the job whose card is under the cursor.
func (m *Model) selectedJob() *job.Job {
	if m.sel.Job == 0 || !m.sel.IsJob() {
		return nil
	}
	f := m.files.Jobs[m.sel.Job]
	if f == nil || !m.matches(f) {
		return nil
	}
	return f
}

// selectedWorker returns the worker terminal of the selected card.
func (m *Model) selectedWorker() (hc.Terminal, bool) {
	if m.goalsOpen {
		return m.tickTerminal(m.selectedGoal())
	}
	if f := m.selectedJob(); f != nil {
		return m.jobWorker(f)
	}
	return hc.Terminal{}, false
}

// jobWorker finds f's worker terminal: one labelled with the job that isn't a grader, else
// the terminal at f.Worker. Among several it prefers f.Worker, then a live one, then the newest.
func (m *Model) jobWorker(f *job.Job) (hc.Terminal, bool) {
	id := f.ID()
	return m.terminalFor(func(term hc.Terminal) bool {
		return term.Job() == id && !term.Judges() && !term.Shapes()
	}, f.Worker)
}

// jobShaper returns job f's live shaping session (rotor job shape, B), if it has one.
func (m *Model) jobShaper(f *job.Job) (hc.Terminal, bool) {
	id := f.ID()
	var out hc.Terminal
	found := false
	for _, t := range m.mirror.Terminals {
		if t.Shapes() && t.Job() == id && t.Live() && (!found || t.Address < out.Address) {
			out, found = t, true
		}
	}
	return out, found
}

// jobGraders returns the graders of f, one per thing they judge (grade.Subjects: each ticket,
// or the whole job): for each, one running or finished but not yet removed.
func (m *Model) jobGraders(f *job.Job) []hc.Terminal {
	var out []hc.Terminal
	for _, subject := range grade.Subjects(f) {
		id := subject.String()
		if g, ok := m.terminalFor(func(term hc.Terminal) bool { return term.Label(hc.LabelGrades) == id && isGrader(term) }, ""); ok {
			out = append(out, g)
		}
	}
	return out
}

func isGrader(term hc.Terminal) bool { return term.Label(hc.LabelRole) == hc.RoleGrader }

// terminalFor picks among the terminals that match: the one at addr, then a live one, then the
// newest. With none matching it falls back to the terminal at addr, if that isn't a grader.
func (m *Model) terminalFor(match func(hc.Terminal) bool, addr string) (hc.Terminal, bool) {
	var cands []hc.Terminal
	for _, term := range m.mirror.Terminals {
		if match(term) {
			cands = append(cands, term)
		}
	}
	if len(cands) == 0 && addr != "" {
		if term, ok := m.mirror.Terminals[addr]; ok && !term.Judges() {
			return term, true
		}
	}
	if len(cands) == 0 {
		return hc.Terminal{}, false
	}
	rank := func(term hc.Terminal) int {
		r := 0
		if addr != "" && term.Address == addr {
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
	if !m.showDetail || !m.showScreen || m.opts.API == nil || m.core != coreUp || m.reading[addr] {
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
