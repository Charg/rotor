package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// reapMsg carries what feature f left behind, for the user to confirm reaping it.
type reapMsg struct {
	f    *feature.Feature
	left reconcile.Leftovers
}

// reap looks up, off the update loop, what feature f's workers left behind (the reconciler's own
// leftovers check), then asks to confirm reaping it.
func (m *Model) reap(f *feature.Feature) tea.Cmd {
	d := m.opts.Dispatcher
	if d == nil {
		m.fail(fmt.Errorf("reap: this board has no dispatcher (no core, or it doesn't hold %s)", lock.Board))
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
		defer cancel()
		left, err := reconcile.FeatureLeftovers(ctx, d.Config, d.Core, d.Git, f)
		if err != nil {
			return NoticeMsg{Err: fmt.Errorf("reap: %w", err)}
		}
		return reapMsg{f: f, left: left}
	}
}

// confirmReap asks to confirm reaping msg's feature, listing what goes. An active feature's
// worker is stopped and its uncommitted changes are lost, so the prompt warns and the reap is
// forced.
func (m *Model) confirmReap(msg reapMsg) {
	f, d := msg.f, m.opts.Dispatcher
	if msg.left.Empty() {
		m.notice, m.noticeErr = f.ID()+": nothing to reap", false
		return
	}
	force := dispatch.Active(f.Status)
	prompt := fmt.Sprintf("reap %s: %s?", f.ID(), msg.left)
	if unsafe := msg.left.Unsafe(); len(unsafe) > 0 && !force {
		// What the reconciler won't reap on its own: say what is lost.
		prompt = fmt.Sprintf("reap %s: %s (%s)?", f.ID(), msg.left, strings.Join(unsafe, ", "))
	}
	if force {
		prompt = fmt.Sprintf("%s is %s: reaping stops its worker and loses uncommitted changes in its worktree. %s",
			f.ID(), f.Status, prompt)
	}
	m.ask(prompt, m.run("reap", func(ctx context.Context) (string, error) {
		_, text, err := action.Reap(ctx, d, f.Serial, force)
		if err != nil && text != "" {
			err = fmt.Errorf("%s (%w)", text, err)
		}
		return text, err
	}))
}

// leftover reports whether the reconciler's last pass held feature id back over something an
// earlier worker left behind, which D reaps.
func (m *Model) leftover(id ticket.ID) bool {
	if m.recon == nil {
		return false
	}
	for _, w := range m.recon.Waiting {
		if w.ID == id && w.Kind == reconcile.WaitLeftover {
			return true
		}
	}
	return false
}
