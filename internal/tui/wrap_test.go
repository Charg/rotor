package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

// wrapFixture is a spec or ticket body with long paragraphs, nested bullets and inline code. Each
// paragraph and bullet ends in a word of its own (lastWords), which the job view must show.
const wrapFixture = "# Select and copy text in the board's right-hand pane\n\n" +
	"## Problem\n\n" +
	"The board captures the mouse (`MouseModeCellMotion`, `internal/tui/view.go:51`) so clicks and the wheel work, which means the terminal can't select text. The right-hand side is mostly text worth copying: the job view's spec, ticket and report content, and the detail pane beside the attention list, with the recent events and their session ids, paraone.\n\n" +
	"There may also be a wrap bug: a screenshot of the job view at a wide terminal shows spec paragraphs cut off at the right edge instead of wrapped, and copying from there would lose text that nobody can then get back without opening the file itself in an editor, paratwo.\n\n" +
	"## Solution\n\n" +
	"- A left press and drag inside a text region (the job view's viewport, the detail pane's body) selects text; a press and release without movement stays a click, so every existing click target works as before, bulletone.\n" +
	"  - The selection is held in content coordinates (line, column), so it survives re-renders and the wheel can scroll during a drag to extend it, and it is drawn with a theme slot, nestedone.\n" +
	"    - On release the selected text (ANSI stripped, trailing padding trimmed) goes to the clipboard through OSC 52 (`tea.SetClipboard`) and the local system clipboard when there is one, deepone.\n" +
	"  - Double-click selects a word, triple-click a line, and `y` copies the open entry's whole markdown source, with its frontmatter dropped before it goes anywhere, nestedtwo.\n" +
	"- The job view's content never runs past the viewport's width, whatever the terminal's width, from a laptop's half screen to a wide monitor's full screen, bullettwo.\n\n" +
	"1. A numbered step that is long enough to wrap on every width the test tries, since a list item's indent is where glamour's own wrapping width and the pane's can disagree, numberone.\n" +
	"2. Another numbered step with `inline code that is rather long and might not break nicely` in the middle of it, numbertwo.\n\n" +
	"> A quoted paragraph that is long enough to wrap on every width the test tries, since the quote's bar and indent take room from the line as well, quoteone.\n"

var lastWords = []string{"paraone", "paratwo", "bulletone", "nestedone", "deepone", "nestedtwo", "bullettwo", "numberone", "numbertwo", "quoteone"}

// checkWrapped checks that no line is wider than w and that every one of lastWords is in lines.
func checkWrapped(t *testing.T, what string, lines []string, w int) {
	t.Helper()
	if len(lines) == 0 {
		t.Fatalf("%s: no lines", what)
	}
	var plain []string
	for i, l := range lines {
		if n := ansi.StringWidth(l); n > w {
			t.Errorf("%s: line %d is %d cells, want at most %d: %q", what, i, n, w, ansi.Strip(l))
		}
		plain = append(plain, ansi.Strip(l))
	}
	all := strings.Join(plain, "\n")
	for _, word := range lastWords {
		if !strings.Contains(all, word) {
			t.Errorf("%s: %q is missing:\n%s", what, word, all)
		}
	}
}

// The job view wraps a spec's and a ticket's content to its viewport on wide terminals too, under
// a hex theme (where glamour puts padding inside colour escapes).
func TestJobViewWrapsWide(t *testing.T) {
	for _, w := range []int{120, 200, 320} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			m, _ := mixed(t)
			useTheme(t, themeMocha)
			send(t, m, tea.WindowSizeMsg{Width: w, Height: 60})
			f := m.files.Jobs[3]
			f.Body = []byte(wrapFixture)
			f.Tickets[0].Body = []byte(wrapFixture)
			m.sel = ticket.JobID(3)
			send(t, m, key("enter"))
			rw := w - max(w/3, 24) - 1
			for _, entry := range []string{"spec", "ticket"} {
				_ = m.Render()
				r, ok := m.regions[regionView]
				if !ok {
					t.Fatal("no viewport region")
				}
				if r.w != rw {
					t.Errorf("%s: viewport %d wide, want %d", entry, r.w, rw)
				}
				checkWrapped(t, entry, r.lines, rw)
				send(t, m, key("j"))
			}
		})
	}
}

// The detail pane beside the attention list keeps its lines inside the pane.
func TestDetailPaneWrapsWide(t *testing.T) {
	for _, w := range []int{120, 200, 320} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			m, _ := mixed(t)
			useTheme(t, themeMocha)
			send(t, m, tea.WindowSizeMsg{Width: w, Height: 60})
			m.sel = ticket.JobID(3)
			out := m.Render()
			pw := w - listWidth(w) - paneGap
			r, ok := m.regions[regionDetail]
			if !ok || r.w != pw {
				t.Fatalf("detail region %+v, want %d wide", r, pw)
			}
			for i, l := range r.lines {
				if n := ansi.StringWidth(l); n > pw {
					t.Errorf("line %d is %d cells, want at most %d: %q", i, n, pw, ansi.Strip(l))
				}
			}
			for _, s := range []string{"Which colour should the board be?", "asked on 00003/02", "02 Relay answers"} {
				if !strings.Contains(ansi.Strip(out), s) {
					t.Errorf("pane lacks %q", s)
				}
			}
		})
	}
}
