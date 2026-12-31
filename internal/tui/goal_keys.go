package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/ticket"
)

// The Goals view's action keys, each through the internal/action function its `rotor goal`
// command calls: n note (modeGoalNote), p pause or resume, a accept, r reopen with a note
// (modeGoalReopen), b budget (modeGoalBudget); l pages the selected tick's transcript, c forks its
// session in a tab to question it, s shows a running tick's screen, and J filters the job list to
// the goal (goalFilter). goalHints lists the ones that apply; a goal's callout keys are a subset.

// goalHints are the action keys that apply to goal g in the Goals view, for the footer: its
// moves by status, the selected tick's transcript and fork when it has a session, a running
// tick's screen, and its jobs.
func (m *Model) goalHints(g *board.GoalInfo) []string {
	if g == nil {
		return nil
	}
	var out []string
	add := func(ok bool, h string) {
		if ok {
			out = append(out, h)
		}
	}
	st := g.Goal.Status
	add(st == goal.Confirm, "a accept")
	add(st == goal.Confirm, "r reopen")
	add(st == goal.Active, "p pause")
	add(st == goal.Held, "p resume")
	add(st.Shared(), "b budget")
	add(st.Shared(), "n note")
	t, ok := m.selectedTick(g)
	add(ok && tickSession(t) != "", "l transcript")
	add(ok && tickSession(t) != "", "c fork")
	add(m.tickRunning(g), "s screen")
	add(len(m.goalJobs(g.Goal.Slug)) > 0, "J jobs")
	return out
}

// tickSession is a timeline tick's Claude Code session, "" before its agent started.
func tickSession(t tickEntry) string {
	if t.log != nil {
		return t.log.Session
	}
	return t.rec.Session
}

// tickRunning reports whether goal g's tick is running now.
func (m *Model) tickRunning(g *board.GoalInfo) bool {
	return g != nil && m.tickState(g).State == director.TickRunning
}

// tickTerminal is goal g's running tick's terminal, whose screen s shows.
func (m *Model) tickTerminal(g *board.GoalInfo) (hc.Terminal, bool) {
	if !m.tickRunning(g) {
		return hc.Terminal{}, false
	}
	t, ok := m.mirror.Terminals[g.Tick.Terminal]
	return t, ok
}

// goalMutates reports whether a Goals view key changes a goal: a read-only board refuses those.
func goalMutates(key string) bool { return strings.Contains("npabr", key) && len(key) == 1 }

// goalAction handles an action key on the selected goal. ok is false for other keys.
func (m *Model) goalAction(key string) (cmd tea.Cmd, ok bool) {
	switch key {
	case "n", "p", "a", "r", "b", "l", "c", "s", "J":
	default:
		return nil, false
	}
	g := m.selectedGoal()
	if g == nil {
		m.fail(fmt.Errorf("%s: no goal selected", key))
		return nil, true
	}
	slug := g.Goal.Slug
	if m.opts.ReadOnly && goalMutates(key) {
		m.fail(fmt.Errorf("%s: read-only board (another board or rotor command holds %s)", key, lock.Board))
		return nil, true
	}
	has := func(h string) bool { return slices.Contains(m.goalHints(g), h) }
	data := m.opts.Data
	switch key {
	case "n":
		if !has("n note") {
			m.fail(fmt.Errorf("note: goal %s is %s: notes steer an active, held or confirm goal", slug, g.Goal.Status))
			return nil, true
		}
		return m.openGoalForm(modeGoalNote, slug, "a steering note for the director's next tick"), true
	case "r":
		if !has("r reopen") {
			m.fail(fmt.Errorf("reopen: goal %s is %s: only a goal the director proposes done is reopened", slug, g.Goal.Status))
			return nil, true
		}
		return m.openGoalForm(modeGoalReopen, slug, "what is still missing; it goes to the director as a steering note"), true
	case "b":
		if !has("b budget") {
			m.fail(fmt.Errorf("budget: goal %s is %s", slug, g.Goal.Status))
			return nil, true
		}
		cmd := m.openGoalForm(modeGoalBudget, slug, "the new budget in dollars, e.g. 500")
		m.answer.SetValue(strconv.FormatFloat(g.Goal.Budget.Total, 'f', -1, 64))
		return cmd, true
	case "p":
		switch g.Goal.Status {
		case goal.Active:
			return m.run("pause", func(context.Context) (string, error) {
				return transitionText(action.PauseGoal(data, ticket.Human, slug, "paused from the board"))
			}), true
		case goal.Held:
			return m.run("resume", func(context.Context) (string, error) {
				return transitionText(action.ResumeGoal(data, ticket.Human, slug))
			}), true
		}
		m.fail(fmt.Errorf("pause: goal %s is %s: only an active goal pauses, a held one resumes", slug, g.Goal.Status))
		return nil, true
	case "a":
		if !has("a accept") {
			m.fail(fmt.Errorf("accept: goal %s is %s: only a goal the director proposes done is accepted", slug, g.Goal.Status))
			return nil, true
		}
		m.ask("accept goal "+slug+" as done?", m.run("accept", func(context.Context) (string, error) {
			return transitionText(action.AcceptGoal(data, ticket.Human, slug))
		}))
		return nil, true
	case "J":
		m.goalFilter = slug
		m.closeGoals()
		m.fixSelection()
		return m.readSelected(), true
	case "s":
		if !m.tickRunning(g) {
			m.fail(fmt.Errorf("screen: goal %s has no running tick", slug))
			return nil, true
		}
		m.showScreen = !m.showScreen
		return m.readSelected(), true
	}
	t, ok := m.selectedTick(g)
	if !ok || tickSession(t) == "" {
		m.fail(fmt.Errorf("%s: goal %s has no tick with a session", key, slug))
		return nil, true
	}
	if key == "l" {
		return m.pageTranscript(slug, t.n), true
	}
	return m.fork(slug, t.n), true
}

// openGoalForm opens a goal form (note, reopen, budget) for goal slug in the answer form's text
// area.
func (m *Model) openGoalForm(md mode, slug, placeholder string) tea.Cmd {
	m.mode, m.goalTarget, m.answerErr = md, slug, ""
	m.answer.Reset()
	m.answer.Placeholder = placeholder
	m.sizeAnswer()
	return m.answer.Focus()
}

// isGoalForm reports whether md is one of the Goals view's forms.
func isGoalForm(md mode) bool {
	return md == modeGoalNote || md == modeGoalReopen || md == modeGoalBudget
}

// goalFormKey handles a key in a goal form: ctrl+s sends it through internal/action, esc cancels.
func (m *Model) goalFormKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBoard
		m.answer.Blur()
		m.notice, m.noticeErr = "cancelled", false
		return m, nil
	case "ctrl+s":
	default:
		m.answerErr = ""
		var cmd tea.Cmd
		m.answer, cmd = m.answer.Update(msg)
		return m, cmd
	}
	text := strings.TrimSpace(m.answer.Value())
	if text == "" {
		m.answerErr = "empty: type it, or esc to cancel"
		return m, nil
	}
	data, slug, md := m.opts.Data, m.goalTarget, m.mode
	var run tea.Cmd
	switch md {
	case modeGoalNote:
		run = m.run("note", func(context.Context) (string, error) {
			id, err := action.NoteGoal(data, slug, text)
			if err != nil {
				return "", err
			}
			return "goal " + slug + ": steering note " + id + " for the next tick", nil
		})
	case modeGoalReopen:
		run = m.run("reopen", func(context.Context) (string, error) {
			return transitionText(action.ReopenGoal(data, ticket.Human, slug, text))
		})
	case modeGoalBudget:
		v, err := action.ParseDollars(text)
		if err != nil {
			m.answerErr = err.Error()
			return m, nil
		}
		run = m.run("budget", func(context.Context) (string, error) {
			if _, err := action.SetGoalBudget(data, ticket.Human, slug, v); err != nil {
				return "", err
			}
			return "goal " + slug + ": budget " + action.Dollars(v), nil
		})
	}
	m.mode = modeBoard
	m.answer.Blur()
	return m, run
}

// goalFormPane is a goal form's title and body above its text area.
func (m *Model) goalFormPane() (title string, body []string) {
	g := m.goalTarget
	switch m.mode {
	case modeGoalNote:
		return "note to goal " + g, []string{stBold.Render("steering note"), stDim.Render("  appended to steering.md; the director's next tick reads and acknowledges it")}
	case modeGoalReopen:
		return "reopen goal " + g, []string{stBold.Render("what is still missing"), stDim.Render("  the goal goes back to active, with this as a steering note for the director")}
	}
	return "budget of goal " + g, []string{stBold.Render("budget.total"), stDim.Render("  dollars; a goal held for its budget resumes with p once this is above its spend")}
}

// pagedMsg is a tick's transcript, rendered, for the pager.
type pagedMsg struct{ title, text string }

// pageTranscript renders goal slug's tick n's transcript (action.TickTranscript) and pages it.
func (m *Model) pageTranscript(slug string, n int) tea.Cmd {
	data, find := m.opts.Data, m.opts.Transcript
	return func() tea.Msg {
		var b strings.Builder
		if err := action.TickTranscript(data, slug, n, find, &b); err != nil {
			return NoticeMsg{Err: fmt.Errorf("transcript: %w", err)}
		}
		return pagedMsg{title: fmt.Sprintf("goal %s tick %d", slug, n), text: b.String()}
	}
}

// page shows text in $PAGER (less when unset), suspending the board until it exits; Options.Page
// replaces it in tests.
func (m *Model) page(msg pagedMsg) tea.Cmd {
	if m.opts.Page != nil {
		return m.opts.Page(msg.title, msg.text)
	}
	f, err := os.CreateTemp("", "rotor-transcript-*.txt")
	if err != nil {
		m.fail(fmt.Errorf("transcript: %w", err))
		return nil
	}
	_, werr := f.WriteString(msg.text)
	if err := f.Close(); werr != nil || err != nil {
		_ = os.Remove(f.Name())
		m.fail(fmt.Errorf("transcript: %w", cmpErr(werr, err)))
		return nil
	}
	path := f.Name()
	return tea.ExecProcess(pagerCommand(path), func(err error) tea.Msg {
		_ = os.Remove(path)
		if err != nil {
			return NoticeMsg{Err: fmt.Errorf("pager: %w", err)}
		}
		return nil
	})
}

// cmpErr is the first non-nil error.
func cmpErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// pagerCommand runs $PAGER (less when unset) on path.
func pagerCommand(path string) *exec.Cmd {
	pager := os.Getenv("PAGER")
	if pager == "" {
		pager = "less"
	}
	return exec.Command("sh", "-c", `exec $0 "$1"`, pager, path)
}

// fork opens a fork of goal slug's tick n (action.ForkTick) in a tab, attaching to it when there
// is no app.
func (m *Model) fork(slug string, n int) tea.Cmd {
	if m.opts.API == nil || m.core != coreUp {
		m.fail(fmt.Errorf("fork: no core"))
		return nil
	}
	cfg := m.opts.Config
	if cfg.Project == "" {
		cfg.Project = m.opts.Project
	}
	s := action.Shape{Config: cfg, App: m.opts.App, Core: m.opts.API, Data: m.opts.Data, Transcript: m.opts.Transcript}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
		defer cancel()
		res, err := action.ForkTick(ctx, s, ticket.Human, slug, n)
		switch {
		case err != nil:
			return NoticeMsg{Err: fmt.Errorf("fork: %w", err)}
		case res.Headless:
			return attachMsg{addr: res.Terminal, what: "fork"}
		}
		return NoticeMsg{Text: res.String()}
	}
}

// goalFilterLine is the top line naming the goal J filtered the job list to.
func (m *Model) goalFilterLine(w int) string {
	return fit(stInfo.Render(glyphGoal+" goal "+m.goalFilter)+stDim.Render(" · its jobs only · esc clears"), w)
}
