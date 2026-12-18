package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/hc"
)

// The detail pane's timeline lists the goal's ticks newest first, "n  age  trigger → summary", a
// failed one with its problem. tab expands the newest: triggers, measure before → after, cost and
// session, actions with reasons and the unreported command flagged; [ and ] move to older and
// newer ticks, and a click on a tick expands it.
func TestGoldenGoalTicks(t *testing.T) {
	m, _ := goalBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 45})
	openGoalsView(t, m)
	send(t, m, key("j"))
	out := m.Render()
	checkSize(t, out, 150, 45)
	plain := ansi.Strip(out)
	for _, want := range []string{
		"13  2h  job-done 00118 → split 00117's leftovers into 00122, 00123; queue 2",
		"12  3h  measure → readied 00121; note n3 acknowledged",
		"11  5h  job-failed 00117 → ✗ no result written",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("timeline lacks %q:\n%s", want, plain)
		}
	}
	golden(t, "goal_ticks", out)

	send(t, m, keyMsg("tab"))
	if !m.tickOpen {
		t.Fatal("tab didn't expand the tick")
	}
	out = m.Render()
	checkSize(t, out, 150, 45)
	golden(t, "goal_tick_expanded", out)
	plain = ansi.Strip(out)
	for _, want := range []string{"─ tick 13", "Measure  61/120 → 62/120", "Cost     $1.84 · session 4f1c2d3e-0000-4000-8000-000000000001 · 4m",
		"job new 00122     00117's error paths are their own job", "job edit 00123    ⚠ unreported"} {
		if !strings.Contains(plain, want) {
			t.Errorf("expanded tick lacks %q", want)
		}
	}

	send(t, m, key("["), key("["))
	if m.tickSel != 11 || !strings.Contains(ansi.Strip(m.Render()), "Problem  no result written") {
		t.Errorf("[ [: tick %d", m.tickSel)
	}
	send(t, m, key("["))
	if m.tickSel != 11 {
		t.Errorf("[ past the oldest: tick %d", m.tickSel)
	}
	send(t, m, key("]"))
	if m.tickSel != 12 {
		t.Errorf("]: tick %d", m.tickSel)
	}
	send(t, m, keyMsg("tab"))
	x, y := at(t, m, "11  5h", 0)
	click(t, m, x, y)
	if m.tickSel != 11 || !m.tickOpen {
		t.Errorf("click: tick %d open %v", m.tickSel, m.tickOpen)
	}
	// Another goal starts at its newest tick.
	send(t, m, key("k"))
	if m.tickSel != 0 {
		t.Errorf("another goal: tick %d", m.tickSel)
	}
}

// A tick whose record isn't collected heads the timeline as running while its agent works, and
// expands to its triggers, terminal and session.
func TestGoalRunningTick(t *testing.T) {
	m, fake := goalBoard(t)
	term, err := fake.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "rotor", hc.LabelRole: hc.RoleDirector}})
	if err != nil {
		t.Fatal(err)
	}
	_ = fake.SetStatus(term.Address, &hc.Status{State: hc.StatusWorking})
	g := &m.files.Goals[1]
	g.Tick = &director.TickRecord{N: 14, Started: now.Add(-time.Minute), Terminal: term.Address, Session: "s-14",
		Triggers: []director.Trigger{{Kind: "queue-low"}}}
	stream := fake.Subscribe(t.Context(), hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 45})
	drain(t, m, stream)
	openGoalsView(t, m)
	send(t, m, key("j"), keyMsg("tab"))
	plain := ansi.Strip(m.Render())
	for _, want := range []string{"14  1m  queue-low → ● running", "─ tick 14", "Agent    terminal " + term.Address + " · session s-14", "director tick 14 running"} {
		if !strings.Contains(plain, want) {
			t.Errorf("lacks %q:\n%s", want, plain)
		}
	}
}
