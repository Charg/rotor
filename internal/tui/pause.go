package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/lock"
)

// togglePause pauses or resumes rotor (key p) through action.Pause and action.Resume, as `rotor
// pause` and `rotor resume` do: on a paused board, or one under the account hold, it resumes. A
// read-only board refuses: it changes what the reconciler does.
func (m *Model) togglePause() tea.Cmd {
	if m.opts.ReadOnly {
		m.fail(fmt.Errorf("p: read-only board (another board or rotor command holds %s)", lock.Board))
		return nil
	}
	data, now := m.opts.Data, m.opts.Now()
	do, what := action.Pause, "pause"
	if m.files.Paused != nil || m.files.Limit != nil {
		do, what = action.Resume, "resume"
	}
	return m.run(what, func(context.Context) (string, error) {
		return do(data, action.Pauser(), now)
	})
}

// boardHints are the footer's keys that act on the whole board rather than the selected card.
func (m *Model) boardHints() []string {
	switch {
	case m.opts.ReadOnly:
		return nil
	case m.files.Paused != nil || m.files.Limit != nil:
		return append([]string{"p resume"}, m.shipHints()...)
	}
	return append([]string{"p pause"}, m.shipHints()...)
}
