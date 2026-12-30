package tui

import (
	"github.com/Charg/rotor/internal/job"
)

// jobRepo is the name of the repo job f works in, for a project of several repos (its card and
// the detail pane name it), else "".
func (m *Model) jobRepo(f *job.Job) string {
	p := m.opts.Config.ProjectOf()
	if !p.Multi() {
		return ""
	}
	if f.Repo != "" {
		return f.Repo
	}
	return p.Primary().Name
}

// maxAttempts is job f's max_attempts: its repo's in a project of several repos, else the
// board's (Options.MaxAttempts).
func (m *Model) maxAttempts(f *job.Job) int {
	if m.opts.Config.MultiRepo() {
		return m.state().RepoConfig(f).MaxAttempts
	}
	return m.opts.MaxAttempts
}
