package tui

import (
	"context"
	"fmt"
	"sort"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/hc"
)

// The g prefix jumps to the project's own terminals: g m focuses mgmt, g p the planner; g g opens
// the Goals view (and closes it). It keeps single letters free for card actions. A pending g is cancelled by esc, by any other key, or
// after GoTimeout.

// GoTimeout is how long a pressed g waits for its second key.
const GoTimeout = 2 * time.Second

// goRoles are the terminals the g prefix jumps to, by second key.
var goRoles = map[string]string{"m": hc.RoleMgmt, "p": hc.RolePlanner}

// goHints are the footer's hints while g is pending.
var goHints = []string{"g g goals", "g m mgmt", "g p planner", "esc cancel"}

// goTimeoutMsg ends the g press numbered seq, unless a later one replaced it.
type goTimeoutMsg struct{ seq int }

// goKey handles a key on the board while g may be pending. ok is false for keys it leaves to the
// board.
func (m *Model) goKey(key string) (cmd tea.Cmd, ok bool) {
	if !m.goPending {
		if key != "g" {
			return nil, false
		}
		m.goPending = true
		m.goSeq++
		seq := m.goSeq
		return tea.Tick(GoTimeout, func(time.Time) tea.Msg { return goTimeoutMsg{seq: seq} }), true
	}
	m.goPending = false
	if role, ok := goRoles[key]; ok {
		return m.focusRole(role), true
	}
	if key == "g" {
		// g g: the Goals view, or back to the board from it.
		if m.goalsOpen {
			m.closeGoals()
		} else {
			m.openGoals("")
		}
		return m.readSelected(), true
	}
	// esc or any other key just cancels.
	return nil, true
}

// roleTerminal returns the project's live terminal with role, the lowest address if there are
// several (as mgmtState shows).
func (m *Model) roleTerminal(role string) (hc.Terminal, bool) {
	var ts []hc.Terminal
	for _, t := range m.mirror.Terminals {
		if t.Label(hc.LabelRole) == role && t.Live() {
			ts = append(ts, t)
		}
	}
	if len(ts) == 0 {
		return hc.Terminal{}, false
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].Address < ts[j].Address })
	return ts[0], true
}

// focusRole shows the project's terminal with role in the app, or attaches to it when there is no
// app, the way f does for a worker. It changes nothing, so a read-only board allows it.
func (m *Model) focusRole(role string) tea.Cmd {
	if m.core != coreUp {
		m.fail(fmt.Errorf("focus %s: no core", role))
		return nil
	}
	t, ok := m.roleTerminal(role)
	if !ok {
		m.fail(fmt.Errorf("no %s terminal: run rotor init", role))
		return nil
	}
	a, addr := m.opts.App, t.Address
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
		defer cancel()
		headless, err := action.Focus(ctx, a, addr)
		switch {
		case err != nil:
			return NoticeMsg{Err: fmt.Errorf("focus %s: %w", role, err)}
		case headless:
			return attachMsg{addr: addr, what: role}
		}
		return NoticeMsg{Text: "focused " + role + " " + addr + " in the app"}
	}
}
