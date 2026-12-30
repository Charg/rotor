package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/job"
)

// report returns done job f's report (a spike's report.md), if it has one: board.Files keeps
// only the reports action.ReportPath allows.
func (m *Model) report(f *job.Job) (board.Report, bool) {
	if _, err := action.ReportPath(f); err != nil {
		return board.Report{}, false
	}
	r, ok := m.files.Reports[f.Serial]
	return r, ok
}

// hasReport reports whether e opens a report for f: a done spike's, or the review report of a
// job in or failed at review.
func (m *Model) hasReport(f *job.Job) bool {
	_, spike := m.report(f)
	_, rev := m.reviewReport(f)
	return spike || rev
}

// openReport opens done job f's report, or the review report of a job in or failed at review, in
// $EDITOR (else vi), suspending the board until the editor exits.
func (m *Model) openReport(f *job.Job) tea.Cmd {
	path, ok := m.reviewReport(f)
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
