package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

func TestDetailShowsVerdictCriteria(t *testing.T) {
	m := newModel(nil, Options{MaxAttempts: 3})
	f := files(tk(t, 1, 9, "rotor", "Grading loop", "in-progress", "attempts: 1\n", fmt.Sprintf(body, "09")))
	f.Verdicts[ticket.ID{Feature: 1, Number: 9}] = Verdict{
		Verdict: "needs_revision",
		Criteria: []Criterion{
			{Text: "retry once on an invalid verdict", Met: true, Evidence: "TestInvalidVerdictRetriesThenFails passes"},
			{Text: "feedback reaches the worker", Met: false, Evidence: "no terminal.send in the diff\nsecond line"},
			{Text: "no evidence given", Met: true},
		},
		Feedback: "send the feedback with terminal.send",
	}
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40}, FilesMsg{Files: f})
	out := ansi.Strip(m.Render())
	for _, want := range []string{
		"verdict needs_revision (2/3 met)",
		"✓ retry once on an invalid verdict",
		"    TestInvalidVerdictRetriesThenFails passes",
		"✗ feedback reaches the worker",
		"    no terminal.send in the diff",
		"✓ no evidence given",
		"send the feedback with terminal.send",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("detail lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "second line") {
		t.Errorf("evidence shows more than its first line:\n%s", out)
	}
}
