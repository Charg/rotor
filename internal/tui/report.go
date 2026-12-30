package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
)

// openReport opens done job f's report, or the review report of a job in or failed at review, in
// $EDITOR (else vi), suspending the board until the editor exits.
func (m *Model) openReport(f *job.Job) tea.Cmd {
	path, ok := m.state().ReviewReport(f)
	if !ok {
		var err error
		if path, err = action.ReportPath(f); err != nil {
			m.fail(fmt.Errorf("report: %w", err))
			return nil
		}
		if _, ok := m.files.Reports[f.Serial]; !ok {
			m.fail(fmt.Errorf("report: job %s has no report: %s is missing", f.ID(), path))
			return nil
		}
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
