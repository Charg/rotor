package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/hc"
)

// escalationLine renders the escalations waiting for mgmt, oldest first, with what mgmt is doing:
// one line above the reconciler's, and none when nothing waits. mgmtX is the cells of the mgmt
// state, which a click focuses; its end is 0 when there is no live mgmt to focus.
func (m *Model) escalationLine(w int) (lines []string, mgmtX [2]int) {
	p := m.files.Escalations
	if len(p) == 0 {
		return nil, mgmtX
	}
	head := stPaneTitle.Render("escalations") + " " + fmt.Sprintf("%d waiting for mgmt", len(p))
	if s := m.mgmtState(); s != "" {
		if _, ok := m.roleTerminal(hc.RoleMgmt); ok {
			x0 := ansi.StringWidth(head) + 2
			mgmtX = [2]int{x0, min(x0+ansi.StringWidth(s), w)}
		}
		head += " (" + s + ")"
	}
	parts := make([]string, len(p))
	for i, e := range p {
		parts[i] = e.String() + stDim.Render(" "+age(m.now.Sub(e.Queued)))
	}
	return []string{fit(head+stDim.Render(": ")+strings.Join(parts, stDim.Render(" · ")), w)}, mgmtX
}

// mgmtState is the live state of the project's mgmt terminal, or says it is missing. It is ""
// while the board has no view of the core.
func (m *Model) mgmtState() string {
	if m.core != coreUp {
		return ""
	}
	t, ok := m.roleTerminal(hc.RoleMgmt)
	if !ok {
		return stErrText.Render("no mgmt terminal: run rotor init")
	}
	return "mgmt " + phase(t.LiveState())
}
