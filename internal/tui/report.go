package tui

import (
	"fmt"
	"os"
	"os/exec"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// report returns done feature f's report (a spike's report.md), if it has one.
func (m *Model) report(f *feature.Feature) (Report, bool) {
	if f.Status != ticket.Done {
		return Report{}, false
	}
	r, ok := m.files.Reports[f.Serial]
	return r, ok
}

// openReport opens done feature f's report in $EDITOR (else vi), suspending the board until the
// editor exits.
func (m *Model) openReport(f *feature.Feature) tea.Cmd {
	r, ok := m.report(f)
	if !ok {
		m.fail(fmt.Errorf("report: feature %s has no report (only a done spike has one)", f.ID()))
		return nil
	}
	if m.opts.Edit != nil {
		return m.opts.Edit(r.Path)
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	return tea.ExecProcess(exec.Command("sh", "-c", `exec $0 "$1"`, editor, r.Path), func(err error) tea.Msg {
		if err != nil {
			return NoticeMsg{Err: fmt.Errorf("open report %s: %w", r.Path, err)}
		}
		return NoticeMsg{Text: "closed report " + r.Path}
	})
}
