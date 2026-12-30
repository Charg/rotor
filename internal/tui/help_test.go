package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

// The board's footer shows the selected job's action keys and at most five others (v, the view
// to switch to, among them), in 120 columns; ? lists every key in groups, including the ones the footer used to show.
func TestGoldenFooterAndHelp(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	m.sel = ticket.JobID(3) // needs-input
	out := m.Render()
	checkSize(t, out, 120, 40)
	golden(t, "footer", out)
	lines := strings.Split(ansi.Strip(out), "\n")
	foot := strings.TrimRight(lines[len(lines)-2], " ")
	hints := m.footerHints()
	actions := m.actionHints()
	// Centred, the actions apart from the rest by a │.
	want := strings.Join(actions, " · ") + "  │  " + strings.Join(hints[len(actions):], " · ")
	if strings.TrimLeft(foot, " ") != want {
		t.Errorf("footer %q, want all of %q", foot, want)
	}
	if left, right := len(foot)-len(strings.TrimLeft(foot, " ")), 120-ansi.StringWidth(foot); left < right-1 || left > right+1 {
		t.Errorf("footer not centred: %d cells left, %d right", left, right)
	}
	// Each hint's key is in the accent, what it does muted, the │ dim.
	raw := strings.Split(out, "\n")[len(lines)-2]
	for _, s := range []string{stKey.Render("a") + stDim.Render(" answer"), stKey.Render("enter") + stDim.Render(" open"), stDim.Render("  │  ")} {
		if !strings.Contains(raw, s) {
			t.Errorf("footer lacks %q: %q", s, raw)
		}
	}
	// A click on a centred hint still acts as its key.
	before, _, _ := strings.Cut(foot, "a answer")
	click(t, m, ansi.StringWidth(before)+2, len(lines)-2)
	if m.mode != modeAnswer {
		t.Errorf("hint click: mode %v, want the answer form", m.mode)
	}
	send(t, m, key("esc"))
	if !slices.Contains(actions, "a answer") || !slices.Equal(hints[:len(actions)], actions) {
		t.Errorf("footer %v doesn't start with the actions %v", hints, actions)
	}
	if rest := hints[len(actions):]; len(rest) > 5 || rest[0] != "v kanban" {
		t.Errorf("footer has %d keys besides the actions: %v", len(rest), rest)
	}

	// Every key the footer used to list.
	old := []string{"←→↑↓ move", "enter open", "tab detail", "/ filter", "b drafts", "d done", m.mouseHint(), "g go to", "q quit", "y copy", "drag copy text"}
	old = append(old, m.boardHints()...)
	for _, f := range m.state().Jobs() {
		m.sel = cardID(f)
		old = append(old, m.actionHints()...)
	}
	m.sel = ticket.JobID(3)

	send(t, m, key("?"))
	if !m.helpOpen {
		t.Fatal("? didn't open the help")
	}
	out = m.Render()
	checkSize(t, out, 120, 40)
	golden(t, "help", out)
	plain := ansi.Strip(out)
	for _, h := range old {
		k, what := helpHint(h)
		if !slices.Contains(m.helpHints(), h) || !strings.Contains(plain, fit(k, helpKeyWidth)+" "+what) {
			t.Errorf("help lacks %q:\n%s", h, plain)
		}
	}
	for _, g := range []string{"Job", "Board", "View", "App"} {
		if !strings.Contains(plain, g) {
			t.Errorf("help lacks the %s group", g)
		}
	}
	// Keys other than ? and esc do nothing while it is open.
	send(t, m, key("d"))
	if m.showDone || !m.helpOpen {
		t.Errorf("d in the help: done shown %v, help open %v", m.showDone, m.helpOpen)
	}
	send(t, m, key("?"))
	if m.helpOpen {
		t.Error("? didn't close the help")
	}
	send(t, m, key("?"), key("esc"))
	if m.helpOpen {
		t.Error("esc didn't close the help")
	}

	// The footer's hints still act as their keys when clicked.
	x, y := at(t, m, "? keys", 0)
	click(t, m, x, y)
	if !m.helpOpen {
		t.Error("? keys hint: help closed")
	}
	send(t, m, key("esc"))
	x, y = at(t, m, "a answer", 0)
	click(t, m, x, y)
	if m.mode != modeAnswer {
		t.Errorf("a answer hint: mode %v", m.mode)
	}
}
