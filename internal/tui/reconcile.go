package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/reconcile"
)

// ReconcileMsg carries one reconcile pass.
type ReconcileMsg struct {
	Pass reconcile.Pass
}

// ProgressMsg says the reconciler started (Running) or ended an action.
type ProgressMsg struct {
	Action  reconcile.Action
	Running bool
}

// Reconcile runs r as one of the board's loops, posting every pass and the start and end of every
// action (ProgressMsg).
func Reconcile(r *reconcile.Reconciler) Loop {
	return func(ctx context.Context, send func(tea.Msg)) {
		r.Progress = func(a reconcile.Action, running bool) { send(ProgressMsg{Action: a, Running: running}) }
		r.Run(ctx, func(p reconcile.Pass) { send(ReconcileMsg{Pass: p}) })
	}
}

// pausedBand describes the pause for the PAUSED band: who and when, and on the board that hosts
// the reconciler, whether an action is still finishing, so the user knows when quitting is safe.
func (m *Model) pausedBand() string {
	s := m.files.Paused.String()
	switch {
	case !m.opts.Reconciling:
		return s
	case m.running != nil:
		return s + " · finishing: " + actionName(*m.running)
	}
	return s + " · idle: safe to quit"
}

// actionName is "dispatch 00004".
func actionName(a reconcile.Action) string { return string(a.Kind) + " " + a.ID.String() }

// reconStatus is the status bar's account of the reconciler, on a board that hosts it: its last
// pass, what it did and what it means to do next, muted with failures in the err slot. It is ""
// on a board that doesn't host it.
func (m *Model) reconStatus() string {
	if !m.opts.Reconciling {
		return ""
	}
	p := m.recon
	if p == nil {
		return stDim.Render("reconciler starting")
	}
	last := stDim.Render(fmt.Sprintf("reconciler last pass %s (%s ago): ", p.At.Format(time.TimeOnly), age(m.now.Sub(p.At))))
	var done string
	switch {
	case p.Err != nil:
		done = stErrText.Render("failed: " + firstLine(p.Err.Error()))
	case len(p.Done) == 0:
		done = stDim.Render("nothing to do")
	default:
		parts := make([]string, len(p.Done))
		for i, o := range p.Done {
			parts[i] = stDim.Render(string(o.Kind) + " " + o.ID.String())
			if o.Kind == reconcile.Escalate {
				// Not always about a ticket: the reason names it.
				parts[i] = stDim.Render(string(o.Kind) + " " + o.Reason)
			}
			if o.Err != nil {
				parts[i] = stErrText.Render(ansi.Strip(parts[i]) + " failed: " + firstLine(o.Err.Error()))
			}
		}
		done = strings.Join(parts, stDim.Render(" · "))
	}
	if p.RecordErr != nil {
		done += stDim.Render(" · ") + stErrText.Render("record failed: "+firstLine(p.RecordErr.Error()))
	}

	var parts []string
	for _, a := range p.Next {
		parts = append(parts, a.String())
	}
	for _, wt := range p.Waiting {
		parts = append(parts, "waiting "+wt.String())
	}
	if len(parts) == 0 {
		parts = []string{"nothing"}
	}
	return last + done + stDim.Render(" · next: "+strings.Join(parts, " · "))
}
