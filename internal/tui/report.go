package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/feature"
)

// report returns done feature f's report (a spike's report.md), if it has one: LoadFiles keeps
// only the reports action.ReportPath allows.
func (m *Model) report(f *feature.Feature) (Report, bool) {
	if _, err := action.ReportPath(f); err != nil {
		return Report{}, false
	}
	r, ok := m.files.Reports[f.Serial]
	return r, ok
}

// openReport opens done feature f's report in $EDITOR (else vi), suspending the board until the
// editor exits.
func (m *Model) openReport(f *feature.Feature) tea.Cmd {
	path, err := action.ReportPath(f)
	if err != nil {
		m.fail(fmt.Errorf("report: %w", err))
		return nil
	}
	if _, ok := m.files.Reports[f.Serial]; !ok {
		m.fail(fmt.Errorf("report: feature %s has no report: %s is missing", f.ID(), path))
		return nil
	}
	if m.opts.Edit != nil {
		return m.opts.Edit(path)
	}
	return tea.ExecProcess(action.EditorCommand(path), func(err error) tea.Msg {
		if err != nil {
			return NoticeMsg{Err: fmt.Errorf("open report %s: %w", path, err)}
		}
		return NoticeMsg{Text: "closed report " + path}
	})
}
