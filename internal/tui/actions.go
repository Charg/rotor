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
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/ticket"
)

// ActionTimeout bounds one action key's work (a transition, a relay, a focus).
const ActionTimeout = 15 * time.Second

// FailReason is the event-log reason of a ticket failed from the board.
const FailReason = "failed from the board"

// mode is what the keyboard is driving: the board, or an open form.
type mode int

const (
	modeBoard   mode = iota
	modeAnswer       // the answer form
	modeConfirm      // a y/n confirmation of a destructive action
	modeLog          // the selected ticket's event log
)

// confirmation is a destructive action waiting for y.
type confirmation struct {
	prompt string
	run    tea.Cmd
}

// attachMsg asks the board to hand the terminal to `hc attach` (focus with no app).
type attachMsg struct{ addr string }

func newAnswerForm() textarea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = "│ "
	ta.Placeholder = "your answer; enter for a new line"
	return ta
}

// actionKey handles a ticket action key on the board. ok is false for other keys.
func (m *Model) actionKey(key string) (cmd tea.Cmd, ok bool) {
	switch key {
	case "r", "a", "f", "l", "x", "R", "m":
	default:
		return nil, false
	}
	if m.opts.ReadOnly && mutates(key) {
		m.fail(fmt.Errorf("%s: read-only board (another board or rotor command holds %s)", key, lock.Board))
		return nil, true
	}
	if f := m.selectedFeature(); f != nil {
		return m.featureKey(key, f), true
	}
	t := m.selected()
	if t == nil {
		m.fail(fmt.Errorf("%s: nothing selected", key))
		return nil, true
	}
	root, id := m.opts.Root, t.ID
	switch key {
	case "r":
		return m.run("ready", func(context.Context) (string, error) {
			return transitionText(action.Ready(root, ticket.Human, id))
		}), true
	case "a":
		if t.Status != ticket.NeedsInput {
			m.fail(fmt.Errorf("answer: %s is %s, not %s", id, t.Status, ticket.NeedsInput))
			return nil, true
		}
		m.mode, m.target, m.answerErr = modeAnswer, id, ""
		m.answer.Reset()
		m.sizeAnswer()
		return m.answer.Focus(), true
	case "f":
		addr := t.Worker
		if term, ok := m.worker(t); ok {
			addr = term.Address
		}
		return m.focus(t.ID, addr), true
	case "l":
		m.mode, m.target, m.logOff = modeLog, id, 0
	case "x":
		if err := ticket.Check(t.Status, ticket.Failed, ticket.Human); err != nil {
			m.fail(fmt.Errorf("fail %s: %w", id, err))
			return nil, true
		}
		m.ask(fmt.Sprintf("fail %s (%s)?", id, t.Status), m.run("fail", func(context.Context) (string, error) {
			return transitionText(action.Fail(root, ticket.Human, id, FailReason))
		}))
	case "R":
		if t.Status != ticket.Failed {
			m.fail(fmt.Errorf("retry: %s is %s, not %s", id, t.Status, ticket.Failed))
			return nil, true
		}
		m.ask(fmt.Sprintf("retry %s (back to ready, attempts reset)?", id), m.run("retry", func(context.Context) (string, error) {
			return transitionText(action.Retry(root, ticket.Human, id))
		}))
	case "m":
		return m.merge(t.ID, t.Status), true
	}
	return nil, true
}

// featureKey handles an action key on feature f's card, calling the same internal/action function
// as the `rotor feature` command: r readies the feature and its draft tickets, a answers its
// worker's question, f focuses its worker, l shows its log and its tickets', x fails it, R retries
// a failed feature and m accepts a review feature locally.
func (m *Model) featureKey(key string, f *feature.Feature) tea.Cmd {
	root, serial, id := m.opts.Root, f.Serial, ticket.FeatureID(f.Serial)
	switch key {
	case "r":
		return m.run("ready", func(context.Context) (string, error) {
			res, err := action.ReadyFeature(root, ticket.Human, serial)
			if err != nil {
				return "", err
			}
			return res.String(), nil
		})
	case "a":
		if f.Status != ticket.NeedsInput {
			m.fail(fmt.Errorf("answer: feature %s is %s, not %s", f.ID(), f.Status, ticket.NeedsInput))
			return nil
		}
		m.mode, m.target, m.answerErr = modeAnswer, id, ""
		m.answer.Reset()
		m.sizeAnswer()
		return m.answer.Focus()
	case "f":
		addr := f.Worker
		if term, ok := m.featureWorker(f); ok {
			addr = term.Address
		}
		return m.focus(id, addr)
	case "l":
		m.mode, m.target, m.logOff = modeLog, id, 0
	case "x":
		if err := feature.Check(f.Status, ticket.Failed, ticket.Human); err != nil {
			m.fail(fmt.Errorf("fail feature %s: %w", f.ID(), err))
			return nil
		}
		m.ask(fmt.Sprintf("fail feature %s (%s)?", f.ID(), f.Status), m.run("fail", func(context.Context) (string, error) {
			return transitionText(action.FailFeature(root, ticket.Human, serial, FailReason))
		}))
	case "R":
		if f.Status != ticket.Failed {
			m.fail(fmt.Errorf("retry: feature %s is %s, not %s", f.ID(), f.Status, ticket.Failed))
			return nil
		}
		m.ask(fmt.Sprintf("retry feature %s (back to ready, attempts reset)?", f.ID()), m.run("retry", func(context.Context) (string, error) {
			res, err := action.RetryFeature(root, ticket.Human, serial)
			if err != nil {
				return "", err
			}
			return res.String(), nil
		}))
	case "m":
		return m.merge(id, f.Status)
	}
	return nil
}

// mutates reports whether an action key changes a feature or ticket: a read-only board refuses
// those.
func mutates(key string) bool { return key != "f" && key != "l" }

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
			return attachMsg{addr: addr}
		}
		return NoticeMsg{Text: "focused worker " + addr + " in the app"}
	}
}

// attach suspends the board and runs `hc attach` on the terminal until the user detaches.
func (m *Model) attach(addr string) tea.Cmd {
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
		return NoticeMsg{Text: "detached from worker " + addr}
	})
}

// modalKey handles a key while a form is open.
func (m *Model) modalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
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
			root, id, api := m.opts.Root, m.target, m.opts.API
			return m, m.run("answer", func(ctx context.Context) (string, error) {
				var res action.AnswerResult
				var err error
				if id.IsFeature() {
					res, err = action.AnswerFeature(ctx, root, api, ticket.Human, id.Feature, text)
				} else {
					res, err = action.Answer(ctx, root, api, ticket.Human, id, text)
				}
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

// actionHints are the action keys that apply to the selected card, for the footer.
func (m *Model) actionHints() []string {
	rw := !m.opts.ReadOnly
	var out []string
	add := func(ok bool, hint string) {
		if ok {
			out = append(out, hint)
		}
	}
	if f := m.selectedFeature(); f != nil {
		_, hasWorker := m.featureWorker(f)
		add(rw && f.Kind != feature.KindInbox && f.Status == ticket.Draft, "r ready")
		add(rw && f.Status == ticket.NeedsInput, "a answer")
		add(hasWorker || f.Worker != "", "f focus")
		add(true, "l log")
		add(rw && feature.Check(f.Status, ticket.Failed, ticket.Human) == nil, "x fail")
		add(rw && f.Status == ticket.Failed, "R retry")
		add(rw && f.Status == ticket.Review, "m merge")
		return out
	}
	t := m.selected()
	if t == nil {
		return nil
	}
	if m.concern(t) {
		// A concern is resolved with rotor concern resolve; it has no worker and is never readied.
		add(true, "l log")
		return out
	}
	_, hasWorker := m.worker(t)
	add(rw && t.Status == ticket.Draft, "r ready")
	add(rw && t.Status == ticket.NeedsInput, "a answer")
	add(hasWorker || t.Worker != "", "f focus")
	add(true, "l log")
	add(rw && ticket.Check(t.Status, ticket.Failed, ticket.Human) == nil, "x fail")
	add(rw && t.Status == ticket.Failed, "R retry")
	add(rw && t.Status == ticket.Review, "m merge")
	return out
}

// modalPane renders the open form (answer or log) in place of the detail pane: as tall as it needs,
// in at most max lines. It returns nil on the board.
func (m *Model) modalPane(w, maxH int) []string {
	if (m.mode != modeAnswer && m.mode != modeLog) || maxH < 2 {
		return nil
	}
	t := m.target
	title := t.String()
	var tk *ticket.Ticket
	var ft *feature.Feature
	switch {
	case t.IsFeature():
		ft = m.files.Features[t.Feature]
	case m.files.Store != nil:
		tk = m.files.Store.Get(t)
	}
	switch {
	case tk != nil:
		title += " " + tk.Title
	case ft != nil:
		title += " " + ft.Title()
	}
	var body []string
	switch m.mode {
	case modeAnswer:
		title = "answer " + title
		q := ""
		switch {
		case tk != nil:
			q = section(tk.Body, "Question")
		case ft != nil:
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

// logLines is the target's event log (a feature's includes its tickets'), newest last, scrolled up by logOff, in at most h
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
	case modeLog:
		return "jk scroll · esc close"
	case modeConfirm:
		return "y confirm · any other key cancels"
	}
	return ""
}
