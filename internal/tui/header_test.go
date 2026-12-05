package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// inboxBoard is a board for project "shop" with two drafts, an in-progress job, three open
// concerns and a resolved one, and five terminals in the core.
func inboxBoard(t *testing.T, project string) *Model {
	t.Helper()
	d1 := spec(t, 1, "one", "First draft", "status: draft\n", tk(t, 1, 1, "one", "A", "draft", "", ""))
	d2 := spec(t, 2, "two", "Second draft", "status: draft\n", tk(t, 2, 1, "two", "B", "draft", "", ""))
	run := spec(t, 3, "run", "Running job", "status: in-progress\n", tk(t, 3, 1, "run", "C", "ready", "", ""))
	var cs []*ticket.Ticket
	for i, title := range []string{"Flaky lock test", "Docs gap", "Slow reap"} {
		cs = append(cs, tk(t, 4, i+1, "inbox", title, "draft", "raised_by: \"00003/01\"\n", ""))
	}
	cs = append(cs, tk(t, 4, 4, "inbox", "Old one", "done", "", ""))
	inbox := spec(t, 4, "inbox", "Concern inbox", "status: draft\nkind: inbox\n", cs...)
	f := files(slices.Concat(d1.Tickets, d2.Tickets, run.Tickets, cs)...)
	f.Jobs = map[int]*job.Job{1: d1, 2: d2, 3: run, 4: inbox}
	m := newModel(hctest.New(), Options{Version: "0.1.0"})
	m.opts.Project = project
	var terms []hc.Terminal
	for i := range 5 {
		terms = append(terms, hc.Terminal{Address: fmt.Sprintf("t%d", i)})
	}
	send(t, m, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot, Terminals: terms}})
	return m
}

// The header names rotor (and a project that isn't rotor) once, then the drafts, the inbox and
// the core. Narrower, it drops the terminal count, the draft hint and the version in turn, and
// never ends a line mid-word. The drafts are counted on the kanban, which hides them.
func TestGoldenHeader(t *testing.T) {
	var out []string
	for _, project := range []string{"rotor", "shop"} {
		m := inboxBoard(t, project)
		send(t, m, tea.WindowSizeMsg{Width: 220, Height: 30})
		onKanban(m)
		full := strings.Fields(ansi.Strip(m.header(220)))
		for _, w := range []int{220, 120, 100, 50, 40, 34, 28, 20, 12} {
			h := m.header(w)
			if n := ansi.StringWidth(h); n != w {
				t.Errorf("%s at %d: header is %d cells", project, w, n)
			}
			plain := ansi.Strip(h)
			for word := range strings.FieldsSeq(plain) {
				if !slices.Contains(full, word) {
					t.Errorf("%s at %d: %q is cut mid-word: %q", project, w, word, plain)
				}
			}
			out = append(out, fmt.Sprintf("%s %3d |%s|", project, w, plain))
		}
	}
	golden(t, "header", strings.Join(out, "\n"))

	// The whole board at the three widths.
	for _, w := range []int{200, 120, 100} {
		m := inboxBoard(t, "rotor")
		send(t, m, tea.WindowSizeMsg{Width: w, Height: 16})
		out := m.Render()
		checkSize(t, out, w, 16)
		golden(t, fmt.Sprintf("header_%d", w), out)
	}

	// The core's other states.
	m := newModel(nil, Options{CoreErr: errors.New("no socket")})
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 10}, FilesMsg{Files: files()})
	if h := ansi.Strip(m.header(120)); !strings.HasSuffix(h, "✗ core") {
		t.Errorf("core down: %q", h)
	}
	m = newModel(hctest.New(), Options{})
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 10}, FilesMsg{Files: files()})
	if h := ansi.Strip(m.header(120)); !strings.HasSuffix(h, "connecting") || strings.Contains(h, "✉") {
		t.Errorf("connecting, no concerns: %q", h)
	}
}

// The header's draft count shows the drafts, and its inbox badge goes to the open concerns.
func TestMouseHeaderBadges(t *testing.T) {
	m := inboxBoard(t, "rotor")
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 30})
	// The attention list shows drafts, so only the kanban counts them in the header.
	if strings.Contains(ansi.Strip(m.header(160)), "draft") {
		t.Errorf("attention list's header counts drafts: %q", ansi.Strip(m.header(160)))
	}
	onKanban(m)
	x, y := at(t, m, "2 drafts", 0)
	click(t, m, x, y)
	if !m.showDrafts {
		t.Error("draft count click: drafts still hidden")
	}
	send(t, m, key("b"))
	x, y = at(t, m, "✉ 3", 0)
	click(t, m, x+1, y)
	if m.sel != (ticket.ID{Job: 4, Number: 1}) {
		t.Errorf("inbox badge click: selected %s", m.sel)
	}
}
