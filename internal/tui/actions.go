package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// ActionTimeout bounds one action key's work (a transition, a relay, a focus).
const ActionTimeout = 15 * time.Second

// FailReason is the event-log reason of a job failed from the board.
const FailReason = "failed from the board"

// mode is what the keyboard is driving: the board, or an open form.
type mode int

const (
	modeBoard      mode = iota
	modeAnswer          // the answer form
	modeWaive           // the waive form: the reason for waiving review
	modeTell            // the tell form: a message for the job's worker
	modeCloseAll        // the close-all form: the note closing a done spike's open proposals
	modeConfirm         // a y/n confirmation of a destructive action
	modeLog             // the selected ticket's event log
	modeGoalNote        // a steering note for the selected goal (goal_keys.go)
	modeGoalReopen      // the reopen form: what a goal proposed done still misses
	modeGoalBudget      // the goal budget form
)

// confirmation is a destructive action waiting for y.
type confirmation struct {
	prompt string
	run    tea.Cmd
}

// attachMsg asks the board to hand the terminal to `hc attach` (focus with no app). what names it
// in the notice: worker, mgmt or planner.
type attachMsg struct{ addr, what string }

// answerPlaceholder is the answer form's placeholder; the waive form, which shares its text area,
// sets its own.
const answerPlaceholder = "your answer; enter for a new line"

func newAnswerForm() textarea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = "│ "
	ta.Placeholder = answerPlaceholder
	return ta
}

// actionKey handles an action key on the selected job's card. ok is false for other keys.
func (m *Model) actionKey(key string) (cmd tea.Cmd, ok bool) {
	if key == "p" {
		return m.togglePause(), true
	}
	if key == "S" || key == "L" {
		return m.shipKey(key), true
	}
	if !isActionKey(key) {
		return nil, false
	}
	if m.opts.ReadOnly && mutates(key) {
		m.fail(fmt.Errorf("%s: read-only board (another board or rotor command holds %s)", key, lock.Board))
		return nil, true
	}
	f := m.selectedJob()
	if c := m.selectedConcern(); c != nil {
		m.fail(fmt.Errorf("%s: %s is a concern: resolve it with rotor concern resolve", key, c.ID))
		return nil, true
	}
	if f == nil {
		m.fail(fmt.Errorf("%s: nothing selected", key))
		return nil, true
	}
	return m.jobKey(key, f), true
}

// jobKey handles an action key on job f's card, calling the same internal/action function
// as the `rotor job` command: r readies the job and its draft tickets, P parks a ready or
// never-dispatched failed one back to draft with its ready tickets, a answers its
// worker's question, f focuses its worker, l shows its log and its tickets', x fails it, R retries
// a failed job, W waives review for one in or failed at review (prompting for the reason), T tells
// its worker a message (prompting for it), m accepts a merging job locally, o opens its PR in the browser, D reaps
// what its workers left behind, e opens a done spike's report or the review report, and V and U
// rebuild and redeliver a merging job's preview (preview.go).
func (m *Model) jobKey(key string, f *job.Job) tea.Cmd {
	data, serial, id := m.opts.Data, f.Serial, ticket.JobID(f.Serial)
	switch key {
	case "V", "U":
		return m.previewKey(key, f)
	case "r":
		return m.run("ready", func(context.Context) (string, error) {
			res, err := action.ReadyJob(data, m.opts.Config.ProjectOf().Names(), m.opts.Config.Tracker.Key, ticket.Human, serial)
			if err != nil {
				return "", err
			}
			return res.String(), nil
		})
	case "P":
		if f.Status != ticket.Ready && f.Status != ticket.Failed {
			m.fail(fmt.Errorf("park: job %s is %s: only a ready or failed job can be parked", f.ID(), f.Status))
			return nil
		}
		m.ask(fmt.Sprintf("park job %s (back to draft)?", f.ID()), m.run("park", func(context.Context) (string, error) {
			res, err := action.ParkJob(data, ticket.Human, serial)
			if err != nil {
				return "", err
			}
			return res.String(), nil
		}))
	case "a":
		if f.Status != ticket.NeedsInput {
			m.fail(fmt.Errorf("answer: job %s is %s, not %s", f.ID(), f.Status, ticket.NeedsInput))
			return nil
		}
		m.mode, m.target, m.answerErr = modeAnswer, id, ""
		m.answer.Reset()
		m.answer.Placeholder = answerPlaceholder
		m.sizeAnswer()
		return m.answer.Focus()
	case "f":
		addr := f.Worker
		if term, ok := m.jobWorker(f); ok {
			addr = term.Address
		}
		return m.focus(id, addr)
	case "B":
		return m.shape(f)
	case "X":
		return m.closeAll(f)
	case "l":
		m.mode, m.target, m.logOff = modeLog, id, 0
	case "x":
		if err := job.Check(f.Kind, f.Status, ticket.Failed, ticket.Human); err != nil {
			m.fail(fmt.Errorf("fail job %s: %w", f.ID(), err))
			return nil
		}
		m.ask(fmt.Sprintf("fail job %s (%s)?", f.ID(), f.Status), m.run("fail", func(context.Context) (string, error) {
			return transitionText(action.FailJob(data, ticket.Human, serial, FailReason))
		}))
	case "R":
		if f.Status != ticket.Failed {
			m.fail(fmt.Errorf("retry: job %s is %s, not %s", f.ID(), f.Status, ticket.Failed))
			return nil
		}
		m.ask(fmt.Sprintf("retry job %s (back to ready, attempts reset)?", f.ID()), m.run("retry", func(context.Context) (string, error) {
			res, err := action.RetryJob(data, m.opts.Config.ProjectOf().Names(), m.opts.Config.Tracker.Key, ticket.Human, serial)
			if err != nil {
				return "", err
			}
			return res.String(), nil
		}))
	case "W":
		if !m.waivable(f) {
			m.fail(fmt.Errorf("waive: job %s is %s: only a job in review, or failed at review, can be waived", f.ID(), f.Status))
			return nil
		}
		m.mode, m.target, m.answerErr = modeWaive, id, ""
		m.answer.Reset()
		m.answer.Placeholder = "why review is waived; it goes in the event log and the PR body"
		m.sizeAnswer()
		return m.answer.Focus()
	case "T":
		if err := action.Tellable(f); err != nil {
			m.fail(fmt.Errorf("tell: %w", err))
			return nil
		}
		m.mode, m.target, m.answerErr = modeTell, id, ""
		m.answer.Reset()
		m.answer.Placeholder = "a message for the worker; enter for a new line"
		m.sizeAnswer()
		return m.answer.Focus()
	case "m":
		return m.merge(id, f.Status)
	case "o":
		return m.openPR(f)
	case "t":
		return m.openRefs(f)
	case "D":
		return m.reap(f)
	case "e":
		return m.openReport(f)
	}
	return nil
}

// isActionKey reports whether key is one of the action keys on a card.
func isActionKey(key string) bool {
	switch key {
	case "r", "P", "a", "T", "f", "B", "X", "l", "x", "R", "W", "m", "o", "t", "D", "e", "V", "U":
		return true
	}
	return false
}

// mutates reports whether an action key changes a job: a read-only board refuses those. B opens
// a session and t opens the browser, changing no job, so a read-only board allows them.
func mutates(key string) bool {
	return key != "f" && key != "B" && key != "l" && key != "o" && key != "t" && key != "e"
}

func (m *Model) fail(err error) { m.notice, m.noticeErr = err.Error(), true }

func (m *Model) ask(prompt string, run tea.Cmd) {
	m.mode, m.confirm = modeConfirm, confirmation{prompt: prompt, run: run}
}

// run does an action off the update loop and reports how it went in the footer.
func (m *Model) run(what string, fn func(ctx context.Context) (string, error)) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
		defer cancel()
		text, err := fn(ctx)
		if err != nil {
			return NoticeMsg{Err: fmt.Errorf("%s: %w", what, err)}
		}
		return NoticeMsg{Text: text}
	}
}

// transitionText describes a transition the way the CLI prints it.
func transitionText(ev events.Event, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return eventText(ev), nil
}

func eventText(ev events.Event) string { return ev.Ticket + ": " + ev.From + " → " + ev.To }

// focus shows id's worker, the terminal at addr, in the app, or attaches to it when there is no
// app.
func (m *Model) focus(id ticket.ID, addr string) tea.Cmd {
	if addr == "" {
		m.fail(fmt.Errorf("focus: %s has no worker", id))
		return nil
	}
	a := m.opts.App
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
		defer cancel()
		headless, err := action.Focus(ctx, a, addr)
		switch {
		case err != nil:
			return NoticeMsg{Err: fmt.Errorf("focus: %w", err)}
		case headless:
			return attachMsg{addr: addr, what: "worker"}
		}
		return NoticeMsg{Text: "focused worker " + addr + " in the app"}
	}
}

// shape opens or focuses draft job f's shaping session (B), as `rotor job shape` does, in f's
// repo; with no app it attaches to it the way f does to a worker.
func (m *Model) shape(f *job.Job) tea.Cmd {
	if err := action.Shapeable(f); err != nil {
		m.fail(fmt.Errorf("brainstorm: %w", err))
		return nil
	}
	if m.shaping[f.Serial] {
		// A second B before the first one's session shows would start a second session.
		m.fail(fmt.Errorf("brainstorm: job %s's shaping session is already opening", f.ID()))
		return nil
	}
	if m.opts.API == nil || m.core != coreUp {
		m.fail(fmt.Errorf("brainstorm: no core"))
		return nil
	}
	cfg := m.repoConfig(f)
	if cfg.Project == "" {
		cfg.Project = m.opts.Project
	}
	s := action.Shape{Config: cfg, App: m.opts.App, Core: m.opts.API, Data: m.opts.Data, Transcript: cost.Find}
	serial := f.Serial
	if m.shaping == nil {
		m.shaping = map[int]bool{}
	}
	m.shaping[serial] = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
		defer cancel()
		res, err := action.ShapeJob(ctx, s, serial)
		done := shapedMsg{serial: serial}
		switch {
		case err != nil:
			done.msg = NoticeMsg{Err: fmt.Errorf("brainstorm: %w", err)}
		case res.Headless:
			done.msg = attachMsg{addr: res.Terminal, what: "shaping session"}
		default:
			done.msg = NoticeMsg{Text: res.String()}
		}
		return done
	}
}

// shapedMsg ends B's work on job serial, which may open its shaping session again; msg is what
// the board does next (a notice, or attaching to the session).
type shapedMsg struct {
	serial int
	msg    tea.Msg
}

// attach suspends the board and runs `hc attach` on the terminal until the user detaches.
func (m *Model) attach(addr, what string) tea.Cmd {
	if m.core != coreUp {
		// hc starts a core when it finds none: only attach to one the board is talking to.
		m.fail(fmt.Errorf("focus: no app, and no core to attach to"))
		return nil
	}
	if m.opts.Attach != nil {
		return m.opts.Attach(addr)
	}
	return tea.ExecProcess(action.AttachCommand(addr), func(err error) tea.Msg {
		if err != nil {
			return NoticeMsg{Err: fmt.Errorf("hc attach %s: %w", addr, err)}
		}
		return NoticeMsg{Text: "detached from " + what + " " + addr}
	})
}

// modalKey handles a key while a form is open.
func (m *Model) modalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if isGoalForm(m.mode) {
		return m.goalFormKey(msg)
	}
	switch m.mode {
	case modeConfirm:
		run := m.confirm.run
		m.mode, m.confirm = modeBoard, confirmation{}
		if key == "y" {
			return m, run
		}
		m.notice, m.noticeErr = "cancelled", false
	case modeLog:
		switch key {
		case "esc", "l", "q":
			m.mode = modeBoard
		case "j", "down":
			m.logOff = max(m.logOff-1, 0)
		case "k", "up":
			m.logOff++
		}
	case modeWaive:
		switch key {
		case "esc":
			m.mode = modeBoard
			m.answer.Blur()
			m.notice, m.noticeErr = "waive cancelled", false
		case "ctrl+s":
			reason := strings.TrimSpace(m.answer.Value())
			if reason == "" {
				m.answerErr = "give a reason: type one, or esc to cancel"
				return m, nil
			}
			m.mode = modeBoard
			m.answer.Blur()
			data, id := m.opts.Data, m.target
			var stop action.ReviewStopper
			if d := m.opts.Dispatcher; d != nil {
				stop = &review.Stage{D: d}
			}
			return m, m.run("waive", func(ctx context.Context) (string, error) {
				res, err := action.WaiveJob(ctx, data, ticket.Human, id.Job, reason, stop)
				if err != nil {
					return "", err
				}
				return res.String(), nil
			})
		default:
			m.answerErr = ""
			var cmd tea.Cmd
			m.answer, cmd = m.answer.Update(msg)
			return m, cmd
		}
	case modeCloseAll:
		switch key {
		case "esc":
			m.mode = modeBoard
			m.answer.Blur()
			m.notice, m.noticeErr = "close all cancelled", false
		case "ctrl+s":
			note := strings.TrimSpace(m.answer.Value())
			if note == "" {
				m.answerErr = "give a note: type one, or esc to cancel"
				return m, nil
			}
			m.mode = modeBoard
			m.answer.Blur()
			return m, m.closeAllRun(m.target.Job, note)
		default:
			m.answerErr = ""
			var cmd tea.Cmd
			m.answer, cmd = m.answer.Update(msg)
			return m, cmd
		}
	case modeTell:
		switch key {
		case "esc":
			m.mode = modeBoard
			m.answer.Blur()
			m.notice, m.noticeErr = "tell cancelled", false
		case "ctrl+s":
			text := strings.TrimSpace(m.answer.Value())
			if text == "" {
				m.answerErr = "empty message: type one, or esc to cancel"
				return m, nil
			}
			m.mode = modeBoard
			m.answer.Blur()
			data, id, api := m.opts.Data, m.target, m.opts.API
			return m, m.run("tell", func(ctx context.Context) (string, error) {
				res, err := action.TellJob(ctx, data, api, ticket.Human, id.Job, action.TellFromPerson, text)
				if err != nil {
					return "", err
				}
				return id.String() + ": " + res.String(), nil
			})
		default:
			m.answerErr = ""
			var cmd tea.Cmd
			m.answer, cmd = m.answer.Update(msg)
			return m, cmd
		}
	case modeAnswer:
		switch key {
		case "esc":
			m.mode = modeBoard
			m.answer.Blur()
			m.notice, m.noticeErr = "answer cancelled", false
		case "ctrl+s":
			text, err := action.AnswerText(m.answer.Value())
			if err != nil {
				m.answerErr = err.Error() + ": type one, or esc to cancel"
				return m, nil
			}
			m.mode = modeBoard
			m.answer.Blur()
			data, id, api := m.opts.Data, m.target, m.opts.API
			return m, m.run("answer", func(ctx context.Context) (string, error) {
				res, err := action.AnswerJob(ctx, data, api, ticket.Human, id.Job, text)
				if err != nil {
					return "", err
				}
				return eventText(res.Event) + " · " + res.String(), nil
			})
		default:
			m.answerErr = ""
			var cmd tea.Cmd
			m.answer, cmd = m.answer.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

// parkable reports whether the footer offers P for f: it is ready, or failed without ever having
// been dispatched. ParkJob decides again, from the log on disk.
func (m *Model) parkable(f *job.Job) bool {
	return job.Check(f.Kind, f.Status, ticket.Draft, ticket.Human) == nil &&
		(f.Status != ticket.Failed || !job.Dispatched(m.files.Events, f.Serial))
}

// actionHints are the action keys that apply to the selected card, for the footer. A read-only
// board shows the mutating ones too, and refuses them, so the board looks the same from either
// side of the lock.
func (m *Model) actionHints() []string {
	var out []string
	add := func(ok bool, hint string) {
		if ok {
			out = append(out, hint)
		}
	}
	if f := m.selectedJob(); f != nil {
		_, hasWorker := m.jobWorker(f)
		add(f.Status == ticket.Draft && job.Check(f.Kind, f.Status, ticket.Ready, ticket.Human) == nil, "r ready")
		add(m.parkable(f), "P park")
		add(f.Status == ticket.NeedsInput, "a answer")
		add(f.Status == ticket.InProgress, "T tell")
		add(hasWorker || f.Worker != "", "f focus")
		open := m.openProposals(f)
		add(action.ShapeableWith(f, open) == nil, "B brainstorm")
		add(len(open) > 0, "X close all")
		add(true, "l log")
		add(job.Check(f.Kind, f.Status, ticket.Failed, ticket.Human) == nil, "x fail")
		add(f.Status == ticket.Failed, "R retry")
		add(m.waivable(f), "W waive")
		add(f.Status == ticket.Merging, "m merge")
		add(m.previewOn(f), "V rebuild preview")
		add(m.previewOn(f), "U redeliver preview")
		add(m.prURL(f) != "", "o open PR")
		add(len(f.TrackerRefs()) > 0, "t tracker")
		add(m.leftover(cardID(f)), "D reap")
		add(m.hasReport(f), "e report")
	}
	return out
}

// modalPane renders the open form (answer or log) in place of the detail pane: as tall as it needs,
// in at most max lines. It returns nil on the board.
func (m *Model) modalPane(w, maxH int) []string {
	if (m.mode != modeAnswer && m.mode != modeWaive && m.mode != modeTell && m.mode != modeCloseAll && m.mode != modeLog && !isGoalForm(m.mode)) || maxH < 2 {
		return nil
	}
	title := m.target.String()
	ft := m.files.Jobs[m.target.Job]
	if ft != nil {
		title += " " + ft.Title()
	}
	var body []string
	switch m.mode {
	case modeGoalNote, modeGoalReopen, modeGoalBudget:
		title, body = m.goalFormPane()
		body = append(body, strings.Split(m.answer.View(), "\n")...)
		if m.answerErr != "" {
			body = append(body, stErrText.Render(m.answerErr))
		}
	case modeAnswer:
		title = "answer " + title
		q := ""
		if ft != nil {
			var on *ticket.Ticket
			if q, on = ft.Question(); on != nil {
				title += " · asked on " + on.ID.String()
			}
		}
		body = append(body, stBold.Render("question"))
		body = append(body, m.questionLines(q)...)
		body = append(body, strings.Split(m.answer.View(), "\n")...)
		if m.answerErr != "" {
			body = append(body, stErrText.Render(m.answerErr))
		}
	case modeWaive:
		title = "waive review of " + title
		body = append(body, stBold.Render("reason"), stDim.Render("  the job moves to merging; the reason goes in the event log, and the PR body lists the waived findings"))
		body = append(body, strings.Split(m.answer.View(), "\n")...)
		if m.answerErr != "" {
			body = append(body, stErrText.Render(m.answerErr))
		}
	case modeCloseAll:
		n := 0
		if ft != nil {
			n = len(m.openProposals(ft))
		}
		title = "close every open proposal of " + title
		body = append(body, stBold.Render("note"), stDim.Render("  closes all "+proposalsText(n)+" with this outcome, for none of them taken up"))
		body = append(body, strings.Split(m.answer.View(), "\n")...)
		if m.answerErr != "" {
			body = append(body, stErrText.Render(m.answerErr))
		}
	case modeTell:
		title = "tell the worker of " + title
		body = append(body, stBold.Render("message"), stDim.Render("  typed into the worker when it is idle, else put in its inbox for its next tool call"))
		body = append(body, strings.Split(m.answer.View(), "\n")...)
		if m.answerErr != "" {
			body = append(body, stErrText.Render(m.answerErr))
		}
	case modeLog:
		title = "log " + title
		body = m.logLines(min(maxH, logHeight) - 1)
	}
	title = ansi.Truncate("─ "+title+" ", w-1, "… ")
	lines := []string{stPaneTitle.Render(title) + stDim.Render(strings.Repeat("─", w-ansi.StringWidth(title)))}
	for _, l := range body {
		if len(lines) == maxH {
			break
		}
		lines = append(lines, fit(l, w))
	}
	return lines
}

// logHeight is the most lines the log pane takes.
const logHeight = 16

// questionLines is the question as the answer form shows it: its last few lines.
func (m *Model) questionLines(q string) []string {
	if q == "" {
		return []string{stDim.Render("  (no open question found)")}
	}
	lines := strings.Split(q, "\n")
	if len(lines) > questionLines {
		lines = append([]string{"  …"}, lines[len(lines)-questionLines:]...)
	}
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return lines
}

// questionLines is how many lines of the question the answer form shows.
const questionLines = 4

// logLines is the target's event log (a job's includes its tickets'), newest last, scrolled up by logOff, in at most h
// lines.
func (m *Model) logLines(h int) []string {
	evs := action.Log(m.files.Events, m.target)
	if len(evs) == 0 {
		return []string{stDim.Render("no events")}
	}
	lines := make([]string, len(evs))
	for i, e := range evs {
		lines[i] = stDim.Render(fmt.Sprintf("%5s ago  ", age(m.now.Sub(e.TS)))) + action.FormatEvent(e)
	}
	h = max(h, 1)
	m.logOff = min(m.logOff, max(len(lines)-h, 0))
	end := len(lines) - m.logOff
	return lines[max(end-h, 0):end]
}

// sizeAnswer fits the answer form to the window.
func (m *Model) sizeAnswer() {
	m.answer.SetWidth(max(m.width-2, 10))
	m.answer.SetHeight(answerHeight)
}

// answerHeight is how many lines the answer form's text area has.
const answerHeight = 6

// modalKeys are the footer's keys while a form is open, or "" on the board.
func (m *Model) modalKeys() string {
	switch m.mode {
	case modeAnswer:
		return "ctrl+s send · enter new line · esc cancel"
	case modeWaive:
		return "ctrl+s waive · enter new line · esc cancel"
	case modeCloseAll:
		return "ctrl+s close all · enter new line · esc cancel"
	case modeTell, modeGoalNote, modeGoalReopen:
		return "ctrl+s send · enter new line · esc cancel"
	case modeGoalBudget:
		return "ctrl+s set · esc cancel"
	case modeLog:
		return "jk scroll · esc close"
	case modeConfirm:
		return "y confirm · any other key cancels"
	}
	return ""
}
