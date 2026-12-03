package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Charg/rotor/internal/hc"
)

// escalationLine renders the escalations waiting for mgmt, oldest first, with what mgmt is doing:
// one line above the reconciler's, and none when nothing waits.
func (m *Model) escalationLine(w int) []string {
	p := m.files.Escalations
	if len(p) == 0 {
		return nil
	}
	head := stPaneTitle.Render("escalations") + " " + fmt.Sprintf("%d waiting for mgmt", len(p))
	if s := m.mgmtState(); s != "" {
		head += " (" + s + ")"
	}
	parts := make([]string, len(p))
	for i, e := range p {
		parts[i] = e.String() + stDim.Render(" "+age(m.now.Sub(e.Queued)))
	}
	return []string{fit(head+stDim.Render(": ")+strings.Join(parts, stDim.Render(" · ")), w)}
}

// mgmtState is the live state of the project's mgmt terminal, or says it is missing. It is ""
// while the board has no view of the core.
func (m *Model) mgmtState() string {
	if m.core != coreUp {
		return ""
	}
	var mgmt []hc.Terminal
	for _, t := range m.mirror.Terminals {
		if t.Label(hc.LabelRole) == hc.RoleMgmt && t.Live() {
			mgmt = append(mgmt, t)
		}
	}
	if len(mgmt) == 0 {
		return stErrText.Render("no mgmt terminal: run rotor init")
	}
	sort.Slice(mgmt, func(i, j int) bool { return mgmt[i].Address < mgmt[j].Address })
	return "mgmt " + phase(mgmt[0].LiveState())
}
