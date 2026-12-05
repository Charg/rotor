package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

// at finds s on the rendered board and returns the cell of its first character: the n-th
// occurrence (from 0), searching from row y0.
func at(t *testing.T, m *Model, s string, n int) (int, int) {
	t.Helper()
	for y, l := range strings.Split(ansi.Strip(m.Render()), "\n") {
		for off := 0; ; {
			i := strings.Index(l[off:], s)
			if i < 0 {
				break
			}
			if n == 0 {
				return ansi.StringWidth(l[:off+i]), y
			}
			n--
			off += i + len(s)
		}
	}
	t.Fatalf("%q not on the board:\n%s", s, ansi.Strip(m.Render()))
	return 0, 0
}

func click(t *testing.T, m *Model, x, y int) {
	t.Helper()
	send(t, m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
}

func wheel(t *testing.T, m *Model, x, y int, down bool) {
	t.Helper()
	b := tea.MouseWheelUp
	if down {
		b = tea.MouseWheelDown
	}
	send(t, m, tea.MouseWheelMsg{X: x, Y: y, Button: b})
}

func TestMouseCardsAndView(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 44})
	if m.sel != ticket.JobID(3) {
		t.Fatalf("selected %s, want 00003, the first under Needs you", m.sel)
	}
	// Click a card in the attention list selects it.
	x, y := at(t, m, "00008  Waits on the board", 0)
	click(t, m, x+3, y)
	if m.sel != ticket.JobID(8) || m.viewing != 0 {
		t.Fatalf("list click: sel %s, viewing %d", m.sel, m.viewing)
	}
	// Click a card selects it; click it again opens the job view.
	x, y = at(t, m, "00003  Ask the human", 0)
	click(t, m, x+3, y)
	if m.sel != ticket.JobID(3) || m.viewing != 0 {
		t.Fatalf("first click: sel %s, viewing %d", m.sel, m.viewing)
	}
	click(t, m, x+3, y+1) // the card's second line is the card too
	if m.viewing != 3 || m.viewIdx != 0 {
		t.Fatalf("second click: viewing %d at %d", m.viewing, m.viewIdx)
	}
	// In the view, click a list row selects it; the wheel moves the list and scrolls the viewport.
	x, y = at(t, m, "02 Relay answers", 0)
	click(t, m, x, y)
	if m.viewIdx != 2 {
		t.Errorf("row click: at %d, want 2", m.viewIdx)
	}
	wheel(t, m, x, y, false)
	if m.viewIdx != 1 {
		t.Errorf("wheel up on the list: at %d, want 1", m.viewIdx)
	}
	f := m.files.Jobs[3]
	f.Tickets[0].Body = []byte(strings.Repeat("line\n\n", 80))
	_ = m.Render()
	wheel(t, m, 120, 10, true)
	if m.vp.YOffset() != wheelLines {
		t.Errorf("wheel on the viewport: offset %d, want %d", m.vp.YOffset(), wheelLines)
	}
	// Footer hint "esc back" acts as esc.
	x, y = at(t, m, "esc back", 0)
	click(t, m, x, y)
	if m.viewing != 0 || m.sel != ticket.JobID(3) {
		t.Errorf("esc hint: viewing %d, sel %s", m.viewing, m.sel)
	}

	// A ticket on the detail pane's Tickets line opens the view on it.
	m.sel = ticket.JobID(4)
	x, y = at(t, m, "○ 02 Parallel graders", 0)
	click(t, m, x+2, y)
	if m.viewing != 4 || m.viewIdx != 2 || m.sel != ticket.JobID(4) {
		t.Errorf("ticket click: viewing %d at %d, sel %s", m.viewing, m.viewIdx, m.sel)
	}
	send(t, m, key("esc"))

	// The Done heading toggles the done section; so does the help overlay's "d done".
	x, y = at(t, m, "Done  1", 0)
	click(t, m, x, y)
	if !m.showDone {
		t.Error("DONE header click: done still collapsed")
	}
	send(t, m, key("?"))
	x, y = at(t, m, "d      done", 0)
	click(t, m, x, y)
	if m.showDone || m.helpOpen {
		t.Errorf("d done in the help: done shown %v, help open %v", m.showDone, m.helpOpen)
	}
}

func TestMouseReferences(t *testing.T) {
	// Wide enough that the held and blocked-by lines aren't cut.
	m := heldBoard(t, now.Add(-10*time.Second))
	send(t, m, tea.WindowSizeMsg{Width: 240, Height: 30})
	x, y := at(t, m, "⚠ held: touches overlap 00001", 0)
	click(t, m, x+ansi.StringWidth("⚠ held: touches overlap ")+2, y)
	if m.sel != ticket.JobID(1) {
		t.Errorf("held reference: selected %s, want 00001", m.sel)
	}

	// A blocker hidden in the drafts shows them.
	mx, _ := mixed(t)
	mx.files.Jobs[8].BlockedBy = []int{1, 2}
	send(t, mx, tea.WindowSizeMsg{Width: 240, Height: 44})
	x, y = at(t, mx, "blocked by 00001 00002", 0)
	click(t, mx, x+len("blocked by 00001 "), y)
	if mx.sel != ticket.JobID(2) || !mx.showDrafts {
		t.Errorf("draft blocker: selected %s, showDrafts %v", mx.sel, mx.showDrafts)
	}
	x, y = at(t, mx, "blocked by 00001 00002", 0)
	click(t, mx, x+len("blocked by "), y)
	if mx.sel != ticket.JobID(1) {
		t.Errorf("blocker: selected %s", mx.sel)
	}
}

func TestMouseWheelColumn(t *testing.T) {
	m := heldBoard(t, now.Add(-10*time.Second))
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 24})
	onKanban(m)
	x, y := at(t, m, "READY", 0)
	wheel(t, m, x+2, y+10, true)
	if m.sel != ticket.JobID(3) {
		t.Errorf("wheel down: selected %s, want 00003", m.sel)
	}
	wheel(t, m, x+2, y+10, true)
	if m.sel != ticket.JobID(3) {
		t.Errorf("wheel past the end: selected %s, want 00003", m.sel)
	}
	wheel(t, m, x+2, y+10, false)
	if m.sel != ticket.JobID(2) {
		t.Errorf("wheel up: selected %s, want 00002", m.sel)
	}
	// The wheel over another column lands on its card.
	x, _ = at(t, m, "IN-PROGRESS", 0)
	wheel(t, m, x+2, y+10, true)
	if m.sel != ticket.JobID(1) {
		t.Errorf("wheel over in-progress: selected %s", m.sel)
	}
}

func TestMouseToggle(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 44})
	if v := m.View(); v.MouseMode != tea.MouseModeCellMotion {
		t.Errorf("mouse mode %v, want cell motion", v.MouseMode)
	}
	send(t, m, key("?"))
	if !strings.Contains(ansi.Strip(m.Render()), "M      mouse on") {
		t.Error("help lacks the mouse state")
	}
	send(t, m, key("esc"), key("M"), key("?"))
	if v := m.View(); v.MouseMode != tea.MouseModeNone {
		t.Errorf("after M: mouse mode %v, want none", v.MouseMode)
	}
	if !strings.Contains(ansi.Strip(m.Render()), "M      mouse off") {
		t.Error("help lacks the mouse state")
	}
}

// A mutating hint on a read-only board is refused exactly like its key.
func TestMouseReadOnlyHint(t *testing.T) {
	m := heldBoard(t, now.Add(-10*time.Second))
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 24})
	x, y := at(t, m, "x fail", 0)
	click(t, m, x, y)
	clicked := m.notice
	m.notice = ""
	send(t, m, key("x"))
	if !m.noticeErr || clicked != m.notice || !strings.Contains(clicked, "x: read-only board") {
		t.Errorf("click notice %q, key notice %q", clicked, m.notice)
	}
	if m.mode != modeBoard {
		t.Errorf("mode %v", m.mode)
	}
}

// The help overlay lists g, and clicking it starts the g chord like pressing g.
func TestMouseGoHint(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 200, Height: 44})
	send(t, m, key("?"))
	x, y := at(t, m, "g      go to", 0)
	click(t, m, x, y)
	if !m.goPending {
		t.Fatal("clicking g go to: g not pending")
	}
	if !strings.Contains(ansi.Strip(m.Render()), "g m mgmt") {
		t.Errorf("footer lacks the go hints:\n%s", ansi.Strip(m.Render()))
	}
}
