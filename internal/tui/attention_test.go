package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// attentionBoard is the mixed board plus 00009, a merging job whose PR waits for a review: it has a
// callout, where merging job 00005 (no PR read yet) has none.
func attentionBoard(t *testing.T) *Model {
	t.Helper()
	m, _ := mixed(t)
	f := m.files
	tt := tk(t, 9, 1, "polish", "Only", "done", "", fmt.Sprintf(body, "01"))
	f.Jobs[9] = spec(t, 9, "polish", "Polish the board", "status: merging\npr: \""+prURLFor(9)+"\"\n", tt)
	f.Since[ticket.JobID(9)] = now.Add(-25 * time.Minute)
	f.PRs = map[int]review.PRSnapshot{9: {URL: prURLFor(9), State: review.StateOpen, Base: "main", Head: "abc", CheckedAt: now,
		ChangedAt: now.Add(-time.Hour), Mergeable: "MERGEABLE", MergeState: "BLOCKED", ReviewDecision: "REVIEW_REQUIRED",
		Checks: review.PRChecks{Passed: 4}}}
	send(t, m, FilesMsg{Files: f})
	return m
}

// sectionIDs maps each attention list section to its jobs' serials.
func sectionIDs(m *Model) map[string][]string {
	out := map[string][]string{}
	for _, s := range m.sections() {
		for _, f := range s.cards {
			out[s.title] = append(out[s.title], f.ID())
		}
	}
	return out
}

// The board opens on the attention list: sections by what a person does, not status columns.
func TestGoldenAttention(t *testing.T) {
	m := attentionBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 50})
	out := m.Render()
	checkSize(t, out, 150, 50)
	golden(t, "attention", out)
	plain := ansi.Strip(out)
	for _, w := range []string{"Needs you  3", "Running  3", "Queued  1", "Drafts  1", "Done  1  (d to show)"} {
		if !strings.Contains(plain, w) {
			t.Errorf("lacks %q:\n%s", w, plain)
		}
	}
	if strings.Contains(plain, "IN-PROGRESS") || strings.Contains(plain, "│") && strings.Contains(plain, "READY") {
		t.Errorf("shows status columns:\n%s", plain)
	}
}

// A job with a callout is under Needs you only, whatever its status; drafts show without b.
func TestAttentionSections(t *testing.T) {
	m := attentionBoard(t)
	got := sectionIDs(m)
	want := map[string][]string{
		"Needs you": {"00003", "00007", "00009"},
		"Running":   {"00001", "00004", "00005"},
		"Queued":    {"00008"},
		"Drafts":    {"00002"},
		"Done":      {"00006"},
	}
	for title, ids := range want {
		if !slices.Equal(got[title], ids) {
			t.Errorf("%s: got %v, want %v", title, got[title], ids)
		}
	}
	seen := map[string]int{}
	for _, ids := range got {
		for _, id := range ids {
			seen[id]++
		}
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("%s is in %d sections", id, n)
		}
	}
	if m.showDrafts {
		t.Fatal("drafts toggled on")
	}
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 50})
	if !strings.Contains(ansi.Strip(m.Render()), "00002  Write the docs") {
		t.Error("draft not on the list without b")
	}
	// The filter narrows every section; an empty one goes.
	send(t, m, key("/"))
	for _, r := range "board" {
		send(t, m, key(string(r)))
	}
	send(t, m, key("enter"))
	if got := sectionIDs(m); len(got) != 3 || !slices.Equal(got["Running"], []string{"00001"}) ||
		!slices.Equal(got["Needs you"], []string{"00009"}) || !slices.Equal(got["Queued"], []string{"00008"}) {
		t.Errorf("filtered: %v", got)
	}
}

// j and k walk the list in displayed order, across sections; ←→ do nothing on it.
func TestAttentionNavigation(t *testing.T) {
	m := attentionBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 50})
	var order []string
	for range 10 {
		order = append(order, m.sel.String())
		send(t, m, key("j"))
	}
	want := []string{"00003", "00007", "00009", "00001", "00004", "00005", "00008", "00002", "00002", "00002"}
	if !slices.Equal(order, want) {
		t.Errorf("j order %v, want %v", order, want)
	}
	send(t, m, key("k"), key("right"), key("left"))
	if m.sel != ticket.JobID(8) {
		t.Errorf("k then ←→: selected %s, want 00008", m.sel)
	}
	// Expanding Done makes it visitable after Drafts.
	send(t, m, key("d"), key("j"), key("j"))
	if m.sel != ticket.JobID(6) {
		t.Errorf("after d: selected %s, want 00006", m.sel)
	}
	// A job that moves between sections keeps the selection.
	m.sel = ticket.JobID(1)
	m.files.Jobs[1].Status = ticket.Failed
	send(t, m, FilesMsg{Files: m.files})
	if m.sel != ticket.JobID(1) || !slices.Contains(sectionIDs(m)["Needs you"], "00001") {
		t.Errorf("moved job: selected %s, sections %v", m.sel, sectionIDs(m))
	}
}

// v switches to the kanban and back.
func TestKanbanToggle(t *testing.T) {
	m := attentionBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 50}, key("v"))
	plain := ansi.Strip(m.Render())
	if !m.kanban || !strings.Contains(plain, "IN-PROGRESS 1") || strings.Contains(plain, "Needs you") {
		t.Errorf("v: want the kanban:\n%s", plain)
	}
	if !strings.Contains(strings.Split(plain, "\n")[0], "1 draft (b)") {
		t.Errorf("kanban header lacks the draft hint:\n%s", plain)
	}
	send(t, m, key("v"))
	plain = ansi.Strip(m.Render())
	if m.kanban || !strings.Contains(plain, "Needs you  3") {
		t.Errorf("v again: want the list:\n%s", plain)
	}
}

// At wide widths the detail pane is right of the list, full height; at 80 columns, and on the
// kanban, it is under the board.
func TestGoldenDetailPlacement(t *testing.T) {
	m := attentionBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 40})
	out := m.Render()
	lines := strings.Split(ansi.Strip(out), "\n")
	title := "─ 00003  Ask the human"
	if !strings.Contains(lines[2], "Needs you  3") || !strings.Contains(lines[2], title) {
		t.Errorf("detail not right of the list at the top:\n%s", lines[2])
	}
	if col := strings.Index(lines[2], title); ansi.StringWidth(lines[2][:col]) != listWidth(150)+paneGap {
		t.Errorf("pane starts at column %d, want %d", ansi.StringWidth(lines[2][:col]), listWidth(150)+paneGap)
	}
	for _, tc := range []struct {
		name   string
		w, h   int
		kanban bool
	}{{"attention_narrow", 80, 40, false}, {"attention_kanban", 150, 40, true}} {
		m := attentionBoard(t)
		send(t, m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
		if tc.kanban {
			send(t, m, key("v"))
		}
		out := m.Render()
		checkSize(t, out, tc.w, tc.h)
		golden(t, tc.name, out)
		for i, l := range strings.Split(ansi.Strip(out), "\n") {
			if strings.Contains(l, title) && !strings.HasPrefix(l, title) {
				t.Errorf("%s: pane title not at column 0 on line %d: %q", tc.name, i, l)
			}
		}
	}
}

// Beside the detail pane, a divider in the border style runs down every board row in the column
// after the list, between the header and the footer.
func TestPaneDivider(t *testing.T) {
	th := slotTheme()
	useTheme(t, th)
	m := attentionBoard(t)
	applyTheme(th) // attentionBoard's New applied the default
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 40})
	out := m.Render()
	lines := strings.Split(out, "\n")
	lw := listWidth(150)
	divider := stBorder.Render("│")
	board := lines[2 : len(lines)-2] // the header and its gap above, the footer and status bar below
	for i, l := range board {
		if got := ansi.Cut(ansi.Strip(l), lw, lw+1); got != "│" {
			t.Errorf("board row %d: column %d is %q, want the divider:\n%s", i+2, lw, got, ansi.Strip(l))
		}
		if !strings.Contains(l, divider) {
			t.Errorf("board row %d: divider not in the border style: %q", i+2, l)
		}
	}
	for _, l := range []string{lines[0], lines[1], lines[len(lines)-2], lines[len(lines)-1]} {
		if ansi.Cut(ansi.Strip(l), lw, lw+1) == "│" {
			t.Errorf("divider outside the board: %q", ansi.Strip(l))
		}
	}
	for _, tc := range []struct {
		w      int
		kanban bool
	}{{80, false}, {150, true}} {
		m := attentionBoard(t)
		send(t, m, tea.WindowSizeMsg{Width: tc.w, Height: 40})
		if tc.kanban {
			send(t, m, key("v"))
		}
		for i, l := range strings.Split(ansi.Strip(m.Render()), "\n") {
			if c := listWidth(tc.w); ansi.Cut(l, c, c+1) == "│" && strings.Count(l, "│") == 1 {
				t.Errorf("width %d kanban %v: divider on row %d: %q", tc.w, tc.kanban, i, l)
			}
		}
	}
}

// Clicks in the right-hand pane land on its callout keys and tickets.
func TestMouseDetailRight(t *testing.T) {
	m := attentionBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 40})
	x, y := at(t, m, "a answer · f focus", 0)
	if x <= listWidth(150) {
		t.Fatalf("callout keys at column %d, not in the right pane", x)
	}
	click(t, m, x, y)
	if m.mode != modeAnswer || m.target != ticket.JobID(3) {
		t.Errorf("callout key click: mode %v, target %s", m.mode, m.target)
	}
	send(t, m, key("esc"))
	x, y = at(t, m, "○ 02 Relay answers", 0)
	if x <= listWidth(150) {
		t.Fatalf("ticket at column %d, not in the right pane", x)
	}
	click(t, m, x+2, y)
	if m.viewing != 3 || m.viewIdx != 2 {
		t.Errorf("ticket click: viewing %d at %d", m.viewing, m.viewIdx)
	}
}

// Beside the detail pane, the list has room for titles of 40 characters.
func TestListTitlesFit(t *testing.T) {
	m := attentionBoard(t)
	title := strings.Repeat("abcdefghij", 4)
	old := m.files.Jobs[9]
	m.files.Jobs[9] = spec(t, 9, "polish", title, "status: merging\npr: \""+prURLFor(9)+"\"\n", old.Tickets...)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 40})
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "00009  "+title+" ") {
		t.Errorf("title cut:\n%s", out)
	}
}

// Section headings are pills: the base on the accent. The header has none.
func TestPills(t *testing.T) {
	th := slotTheme()
	useTheme(t, th)
	if !sameColor(stPill.GetBackground(), th.Accent) || !sameColor(stPill.GetForeground(), th.Base) {
		t.Errorf("pill: %v on %v, want base on accent", stPill.GetForeground(), stPill.GetBackground())
	}
	if !sameColor(stKey.GetForeground(), th.Accent) {
		t.Errorf("footer key: %v, want the accent", stKey.GetForeground())
	}
	m := attentionBoard(t)
	applyTheme(th) // attentionBoard's New applied the default
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 50})
	out := m.Render()
	if strings.Contains(out, stPill.Render(" rotor ")) {
		t.Error("the header shows a rotor pill")
	}
	for _, want := range []string{stPill.Render(" Needs you ") + stDim.Render(" 3"), stPill.Render(" Done ")} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks pill %q", want)
		}
	}
	useTheme(t, themeANSI)
	if _, none := stPill.GetBackground().(lipgloss.NoColor); none {
		t.Error("ansi pill has no background")
	}
}

// Every row of a section, from its heading to its last card, starts with a rail coloured by
// what the section means; the blank line between two sections has none.
func TestSectionRails(t *testing.T) {
	th := slotTheme()
	useTheme(t, th)
	m := attentionBoard(t)
	applyTheme(th) // attentionBoard's New applied the default
	send(t, m, key("d"))
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 60})
	want := map[string]*lipgloss.Style{"Needs you": &stRailWarn, "Running": &stRailInfo, "Queued": &stRailMuted,
		"Drafts": &stRailMuted, "Done": &stRailMuted}
	for _, s := range m.sections() {
		if s.rail != want[s.title] {
			t.Errorf("%s: wrong rail style", s.title)
		}
	}
	if !sameColor(stRailWarn.GetForeground(), th.Warn) || !sameColor(stRailInfo.GetForeground(), th.Info) ||
		!sameColor(stRailMuted.GetForeground(), th.Muted) {
		t.Errorf("rails: %v %v %v, want warn, info, muted", stRailWarn.GetForeground(), stRailInfo.GetForeground(),
			stRailMuted.GetForeground())
	}
	out := m.Render()
	for title, st := range want {
		if head := " " + st.Render(rail) + stPill.Render(" "+title+" "); !strings.Contains(out, head) {
			t.Errorf("%s heading lacks its rail %q", title, head)
		}
	}
	// Walk the list column: inside a section every row has the rail, between sections none.
	lw := listWidth(150)
	section := ""
	rows := strings.Split(ansi.Strip(out), "\n")
	for i, l := range rows[1 : len(rows)-2] { // between the header and the footer
		l = ansi.Cut(l, 0, lw)
		for title := range want {
			if strings.HasPrefix(l, " "+rail+" "+title+" ") {
				section = title
			}
		}
		if section == "" || strings.TrimSpace(l) == "" && !strings.HasPrefix(l, " "+rail) {
			continue
		}
		if !strings.HasPrefix(l, " "+rail) {
			t.Errorf("row %d in %s has no rail: %q", i+1, section, l)
		}
	}
	plain := strings.Split(ansi.Strip(out), "\n")
	for i, l := range plain[:len(plain)-1] {
		next := plain[i+1]
		if strings.Contains(next, rail+" Running ") && strings.HasPrefix(l, " "+rail) {
			t.Errorf("blank line before Running has a rail: %q", l)
		}
	}
	// The selected card's block sits right of the rail.
	surface, _, _ := strings.Cut(stSurface.Render("x"), "x")
	if card := " " + stRailWarn.Render(rail) + surface; !strings.Contains(out, card) {
		t.Errorf("selected card not on the surface right of its rail")
	}
	// Below NarrowWidth, with the pane under the list, there are no rails.
	send(t, m, tea.WindowSizeMsg{Width: 80, Height: 60})
	if narrow := ansi.Strip(m.Render()); strings.Contains(narrow, rail+" Needs you") || strings.Contains(narrow, " "+rail+" 00") {
		t.Errorf("rails at 80 columns:\n%s", narrow)
	}
	// The ansi theme has no Surface; the rails still have a colour.
	useTheme(t, themeANSI)
	for _, st := range []lipgloss.Style{stRailWarn, stRailInfo} {
		if _, none := st.GetForeground().(lipgloss.NoColor); none {
			t.Error("ansi rail has no colour")
		}
	}
}

// In a short window the list scrolls to keep the selected card, both its lines, in view, and a
// click on a card of the scrolled list lands on it.
func TestAttentionScroll(t *testing.T) {
	m := attentionBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 14})
	for range 7 {
		send(t, m, key("j"))
	}
	if m.sel != ticket.JobID(2) {
		t.Fatalf("selected %s, want 00002", m.sel)
	}
	plain := ansi.Strip(m.Render())
	if !strings.Contains(plain, "00002  Write the docs") || !strings.Contains(plain, "●○ 1/2 · 22m") || !strings.Contains(plain, "↑ ") {
		t.Errorf("selected card scrolled out:\n%s", plain)
	}
	out := m.Render()
	for _, want := range []string{stRailMuted.Render(rail) + stPill.Render(" Drafts "), stRailMuted.Render(rail) + stPill.Render(" Queued ")} {
		if !strings.Contains(out, want) {
			t.Errorf("scrolled list lost a rail %q:\n%s", want, plain)
		}
	}
	for l := range strings.SplitSeq(plain, "\n") {
		if l = ansi.Cut(l, 0, listWidth(150)); strings.Contains(l, "Write the docs") && !strings.HasPrefix(l, " "+rail+" 00002") {
			t.Errorf("scrolled card lost its rail: %q", l)
		}
	}
	send(t, m, key("k"))
	x, y := at(t, m, "00005  One PR per feature", 0)
	click(t, m, x, y+1)
	if m.sel != ticket.JobID(5) {
		t.Errorf("click on a card in the scrolled list: selected %s, want 00005", m.sel)
	}
}
