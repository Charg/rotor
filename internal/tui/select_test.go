package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

func press(t *testing.T, m *Model, x, y int) {
	t.Helper()
	send(t, m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
}

func motion(t *testing.T, m *Model, x, y int) {
	t.Helper()
	send(t, m, tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
	_ = m.Render()
}

func release(t *testing.T, m *Model, x, y int) {
	t.Helper()
	send(t, m, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	_ = m.Render()
}

// dragTo presses at (x0, y0), moves to (x1, y1) and releases there.
func dragTo(t *testing.T, m *Model, x0, y0, x1, y1 int) {
	t.Helper()
	_ = m.Render()
	press(t, m, x0, y0)
	motion(t, m, x1, y1)
	release(t, m, x1, y1)
}

// selectView is the mixed board at 160x44 with job 00003's spec open in the job view, its body
// replaced by body.
func selectView(t *testing.T, body string) *Model {
	t.Helper()
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 44})
	m.sel = ticket.JobID(3)
	m.files.Jobs[3].Body = []byte(body)
	send(t, m, key("enter"))
	if m.viewing != 3 {
		t.Fatalf("viewing %d, want 3", m.viewing)
	}
	_ = m.Render()
	return m
}

func TestSelectDragInView(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n\ndelta epsilon\n")
	x, y := at(t, m, "beta gamma", 0)
	dragTo(t, m, x, y, x+len("beta gamma")-1, y)
	if got := m.selectedText(); got != "beta gamma" {
		t.Errorf("one line: %q, want %q", got, "beta gamma")
	}
	// Backwards and over several lines: from the end of "delta" up to "beta".
	dx, dy := at(t, m, "delta epsilon", 0)
	dragTo(t, m, dx+len("delta")-1, dy, x, y)
	if got, want := m.selectedText(), "beta gamma\n\ndelta"; got != want {
		t.Errorf("several lines: %q, want %q", got, want)
	}
	// A drag past the end of a line takes the line's text, not its padding.
	dragTo(t, m, x, y, x+80, y)
	if got := m.selectedText(); got != "beta gamma" {
		t.Errorf("past the end: %q", got)
	}
}

func TestSelectClickSelectsNothing(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n")
	x, y := at(t, m, "beta", 0)
	press(t, m, x, y)
	release(t, m, x, y)
	if m.pick.active() || m.selectedText() != "" {
		t.Errorf("a click selected %q", m.selectedText())
	}
	// A press in the view's list is still a click on its row.
	rx, ry := at(t, m, "02 Relay answers", 0)
	press(t, m, rx, ry)
	motion(t, m, rx+4, ry)
	release(t, m, rx+4, ry)
	if m.viewIdx != 2 || m.pick.region != 0 {
		t.Errorf("row press: at %d, selection %+v", m.viewIdx, m.pick)
	}
}

func TestSelectSurvivesScrollAndRender(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n\n"+strings.Repeat("filler\n\n", 60))
	x, y := at(t, m, "beta gamma", 0)
	dragTo(t, m, x, y, x+len("beta gamma")-1, y)
	wheel(t, m, x, y, true)
	_ = m.Render()
	if m.vp.YOffset() == 0 {
		t.Fatal("the wheel didn't scroll")
	}
	if got := m.selectedText(); got != "beta gamma" {
		t.Errorf("after scrolling: %q", got)
	}
	send(t, m, FilesMsg{Files: m.files})
	_ = m.Render()
	if got := m.selectedText(); got != "beta gamma" {
		t.Errorf("after a reload: %q", got)
	}
	// Another entry is other content: the selection goes.
	send(t, m, key("j"))
	_ = m.Render()
	if m.pick.region != 0 {
		t.Errorf("selection kept on another entry: %+v", m.pick)
	}
}

func TestSelectDragScrollsView(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n\n"+strings.Repeat("filler\n\n", 60))
	x, y := at(t, m, "beta gamma", 0)
	r := m.regions[regionView]
	press(t, m, x, y)
	for range 5 {
		motion(t, m, x, r.y0+r.h+2)
	}
	if m.vp.YOffset() != 5 {
		t.Errorf("dragging below the viewport: offset %d, want 5", m.vp.YOffset())
	}
	release(t, m, x, r.y0+r.h+2)
	if got := m.selectedText(); !strings.HasPrefix(got, "beta gamma\n") || !strings.Contains(got, "filler") {
		t.Errorf("selected %q", got)
	}
}

func TestSelectMultiClick(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n")
	x, y := at(t, m, "beta", 0)
	for range 2 {
		press(t, m, x+1, y)
		release(t, m, x+1, y)
	}
	if got := m.selectedText(); got != "beta" {
		t.Errorf("double click: %q, want beta", got)
	}
	press(t, m, x+1, y)
	release(t, m, x+1, y)
	if got := m.selectedText(); got != "alpha beta gamma" {
		t.Errorf("triple click: %q, want the line", got)
	}
}

func TestSelectEsc(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n")
	x, y := at(t, m, "beta", 0)
	dragTo(t, m, x, y, x+3, y)
	send(t, m, key("esc"))
	if m.pick.region != 0 || m.viewing != 3 {
		t.Errorf("esc: selection %+v, viewing %d", m.pick, m.viewing)
	}
	send(t, m, key("esc"))
	if m.viewing != 0 {
		t.Error("the second esc didn't close the view")
	}
}

func TestSelectClickElsewhereClears(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n")
	x, y := at(t, m, "beta", 0)
	dragTo(t, m, x, y, x+3, y)
	rx, ry := at(t, m, "02 Relay answers", 0)
	press(t, m, rx, ry)
	if m.pick.region != 0 {
		t.Errorf("click elsewhere kept %+v", m.pick)
	}
}

func TestSelectDetailPane(t *testing.T) {
	for _, w := range []int{160, 90} {
		m, _ := mixed(t)
		send(t, m, tea.WindowSizeMsg{Width: w, Height: 44})
		_ = m.Render()
		x, y := at(t, m, "Which colour should the board be?", 0)
		dragTo(t, m, x, y, x+len("Which colour")-1, y)
		if got := m.selectedText(); got != "Which colour" {
			t.Errorf("width %d: selected %q", w, got)
		}
		// Over two lines of the pane.
		ax, ay := at(t, m, "asked on 00003/02", 0)
		dragTo(t, m, x, y, ax+len("asked on")-1, ay)
		if got, want := m.selectedText(), "Which colour should the board be?\n┃ asked on"; got != want {
			t.Errorf("width %d: selected %q, want %q", w, got, want)
		}
		// A press on the left side is a click and never a selection.
		cx, cy := at(t, m, "00001  Board shows features", 0)
		press(t, m, cx+3, cy)
		motion(t, m, cx+10, cy)
		release(t, m, cx+10, cy)
		if m.pick.region != 0 || m.sel != ticket.JobID(1) {
			t.Errorf("width %d: card press: selection %+v, sel %s", w, m.pick, m.sel)
		}
		// A ticket on the pane's Tickets line still opens the view.
		m.sel = ticket.JobID(4)
		tx, ty := at(t, m, "○ 02 Parallel graders", 0)
		click(t, m, tx+2, ty)
		if m.viewing != 4 || m.viewIdx != 2 {
			t.Errorf("width %d: ticket click: viewing %d at %d", w, m.viewing, m.viewIdx)
		}
	}
}

func TestSelectStyle(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n")
	useTheme(t, slotTheme())
	before := m.Render()
	x, y := at(t, m, "beta gamma", 0)
	dragTo(t, m, x, y, x+len("beta gamma")-1, y)
	m.notice = "" // the copy's notice
	after := m.Render()
	if strings.Contains(before, stSelect.Render("beta gamma")) {
		t.Fatal("selection style before selecting")
	}
	line := strings.Split(after, "\n")[y]
	if !strings.Contains(line, stSelect.Render("beta gamma")) {
		t.Errorf("selected cells not in the selection style: %q", line)
	}
	if strings.Contains(line, stSelect.Render("alpha")) || strings.Contains(line, stSelect.Render("alpha beta gamma")) {
		t.Errorf("unselected cells styled: %q", line)
	}
	if ansi.Strip(after) != ansi.Strip(before) {
		t.Error("selecting changed the text")
	}
	esc := "48;2;0;0;5" // the slot theme's accent as a background
	if n, b := strings.Count(after, esc), strings.Count(before, esc); n != b+1 {
		t.Errorf("selection background %d times, want %d", n, b+1)
	}
}
