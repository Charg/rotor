package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/ticket"
)

// openProposals are done spike f's open proposals, as the board last loaded them (Files.Proposals);
// none for any other job.
func (m *Model) openProposals(f *job.Job) []*proposal.Proposal {
	if !action.Triage(f) {
		return nil
	}
	return proposal.OpenOf(m.files.Proposals[f.Serial])
}

// proposalsText is "1 proposal" or "<n> proposals".
func proposalsText(n int) string {
	if n == 1 {
		return "1 proposal"
	}
	return fmt.Sprintf("%d proposals", n)
}

// conclusion is done spike f's report's ## Conclusion on one line, "" when it has none.
func (m *Model) conclusion(f *job.Job) string {
	r, ok := m.report(f)
	if !ok {
		return ""
	}
	return strings.Join(strings.Fields(r.Conclusion), " ")
}

// proposalLines lists done spike f's kept proposals for the expanded pane: each one's ID, status,
// kind and title, and a closed one's outcome.
func (m *Model) proposalLines(f *job.Job) []string {
	ps := m.files.Proposals[f.Serial]
	if len(ps) == 0 || !action.Triage(f) {
		return nil
	}
	open := len(proposal.OpenOf(ps))
	lines := []string{stBold.Render("Proposals") + "  " + stDim.Render(fmt.Sprintf("%d open of %d", open, len(ps)))}
	for _, p := range ps {
		status := stWarn.Render(string(p.Status))
		if p.Status == proposal.Closed {
			status = stDim.Render(string(p.Status))
		}
		l := "  " + proposal.Ref(p.ID.N) + " " + status + " " + stDim.Render(p.KindName()) + " " + p.Title
		if p.Outcome != "" {
			l += stDim.Render(" · " + p.Outcome)
		}
		lines = append(lines, l)
	}
	return lines
}

// closeAll opens the close-all form (X) for done spike f: one note closes every open proposal,
// for "none of them".
func (m *Model) closeAll(f *job.Job) tea.Cmd {
	open := m.openProposals(f)
	if len(open) == 0 {
		m.fail(fmt.Errorf("close all: job %s has no open proposals", f.ID()))
		return nil
	}
	m.mode, m.target, m.answerErr = modeCloseAll, ticket.JobID(f.Serial), ""
	m.answer.Reset()
	m.answer.Placeholder = "why none of them is taken up, e.g. won't do: <reason>"
	m.sizeAnswer()
	return m.answer.Focus()
}

// closeAllRun closes every open proposal of spike serial with note (action.CloseProposal, as
// `rotor proposal close` does), reading them afresh.
func (m *Model) closeAllRun(serial int, note string) tea.Cmd {
	data := m.opts.Data
	return m.run("close all", func(context.Context) (string, error) {
		f, err := job.Find(data, serial)
		if err != nil {
			return "", err
		}
		open := action.OpenProposals(f)
		if len(open) == 0 {
			return "", fmt.Errorf("job %s has no open proposals", f.ID())
		}
		for _, p := range open {
			if _, err := action.CloseProposal(data, ticket.Human, p.ID, note, nil); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("%s: closed %s: %s", f.ID(), proposalsText(len(open)), note), nil
	})
}
