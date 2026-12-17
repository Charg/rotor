package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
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

// The header holds a project that isn't rotor and the drafts on the left, and the core, the inbox
// and the terminal count on the right; never a "rotor" pill or the version. Narrower, it drops the
// terminal count, the draft hint, the project, the drafts and the inbox in turn, the core last,
// and never ends a line mid-word. The drafts are counted on the kanban, which hides them.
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
			if strings.Contains(h, stPill.Render(" rotor ")) || strings.Contains(plain, "0.1.0") {
				t.Errorf("%s at %d: header shows the rotor pill or the version: %q", project, w, plain)
			}
			for word := range strings.FieldsSeq(plain) {
				if !slices.Contains(full, word) {
					t.Errorf("%s at %d: %q is cut mid-word: %q", project, w, word, plain)
				}
			}
			out = append(out, fmt.Sprintf("%s %3d |%s|", project, w, plain))
		}
	}
	golden(t, "header", strings.Join(out, "\n"))

	// The right: the core, the mail when there is any, the terminals.
	m := inboxBoard(t, "rotor")
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	if h := ansi.Strip(m.header(120)); !strings.HasSuffix(h, "● core · ✉ 3 · 5 terms") {
		t.Errorf("core up, concerns: %q", h)
	}
	// Narrow enough to lose the terminals, the mail stays beside the core.
	if h := ansi.Strip(m.header(14)); strings.TrimSpace(h) != "● core · ✉ 3" {
		t.Errorf("narrow: %q", h)
	}
	if h := ansi.Strip(m.header(8)); strings.TrimSpace(h) != "● core" {
		t.Errorf("narrowest: %q", h)
	}
	m.opts.Project = "shop"
	onKanban(m)
	// Terms, then the draft hint, then the project go before the drafts and the mail.
	for _, c := range []struct {
		w    int
		want string
	}{
		{42, "shop  2 drafts (b)  ● core · ✉ 3 · 5 terms"},
		{41, "shop  2 drafts (b)  ● core · ✉ 3"},
		{31, "shop  2 drafts  ● core · ✉ 3"},
		{27, "2 drafts  ● core · ✉ 3"},
		{21, "● core · ✉ 3"},
	} {
		if h := strings.Join(strings.Fields(ansi.Strip(m.header(c.w))), " "); h != strings.Join(strings.Fields(c.want), " ") {
			t.Errorf("at %d: %q, want %q", c.w, h, c.want)
		}
	}

	// The whole board at the three widths.
	for _, w := range []int{200, 120, 100} {
		m := inboxBoard(t, "rotor")
		send(t, m, tea.WindowSizeMsg{Width: w, Height: 16})
		out := m.Render()
		checkSize(t, out, w, 16)
		golden(t, fmt.Sprintf("header_%d", w), out)
	}

	// No concerns: no mail.
	m = newModel(hctest.New(), Options{})
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 10}, FilesMsg{Files: files()},
		CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot, Terminals: []hc.Terminal{{Address: "t0"}, {Address: "t1"}, {Address: "t2"}, {Address: "t3"}, {Address: "t4"}}}})
	if h := ansi.Strip(m.header(120)); !strings.HasSuffix(h, "  ● core · 5 terms") || strings.Contains(h, "✉") {
		t.Errorf("core up, no concerns: %q", h)
	}

	// The core's other states.
	m = newModel(nil, Options{CoreErr: errors.New("no socket")})
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 10}, FilesMsg{Files: files()})
	if h := ansi.Strip(m.header(120)); !strings.HasSuffix(h, "✗ core") {
		t.Errorf("core down: %q", h)
	}
	down := inboxBoard(t, "rotor")
	down.core = coreDown
	if h := ansi.Strip(down.header(120)); !strings.HasSuffix(h, "  ✗ core · ✉ 3") {
		t.Errorf("core down, concerns: %q", h)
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

// The status bar ends with rotor's version, muted, after the reconciler's part or alone. The
// version goes before the reconciler's part is cut, and a confirmation hides it.
func TestStatusBarVersion(t *testing.T) {
	bar := func(m *Model, w int) string {
		t.Helper()
		b := m.statusBar(w)
		if n := ansi.StringWidth(b); n != w {
			t.Errorf("status bar is %d cells, want %d: %q", n, w, ansi.Strip(b))
		}
		return ansi.Strip(b)
	}
	m := newModel(hctest.New(), Options{Version: "v0.14.0", Reconciling: true})
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20}, FilesMsg{Files: files()},
		ReconcileMsg{Pass: reconcile.Pass{At: now.Add(-3 * time.Second)}})
	if !strings.Contains(m.statusBar(120), stDim.Render("v0.14.0")) {
		t.Error("version is not muted")
	}
	if b := bar(m, 120); !strings.HasSuffix(b, "next: nothing · v0.14.0") {
		t.Errorf("with the reconciler: %q", b)
	}
	recon := ansi.StringWidth(m.reconStatus())

	// A notice that leaves room for the reconciler but not the version: the version goes, the
	// reconciler's part stays whole.
	notice := strings.Repeat("n", 120-3-recon-2)
	send(t, m, NoticeMsg{Text: notice})
	if b := bar(m, 120); !strings.HasPrefix(b, notice) || strings.Contains(b, "v0.14.0") || !strings.HasSuffix(b, "next: nothing") {
		t.Errorf("long notice: %q", b)
	}
	// Longer still: the reconciler's part is cut.
	send(t, m, NoticeMsg{Text: notice + "nnnnn"})
	if b := bar(m, 120); strings.Contains(b, "v0.14.0") || !strings.HasSuffix(b, "…") {
		t.Errorf("longer notice: %q", b)
	}

	// No reconciler: the version alone on the right, beside a notice too.
	m = newModel(hctest.New(), Options{Version: "v0.14.0"})
	send(t, m, tea.WindowSizeMsg{Width: 80, Height: 20}, FilesMsg{Files: files()})
	if b := bar(m, 80); strings.TrimSpace(b) != "v0.14.0" || !strings.HasSuffix(b, "v0.14.0") {
		t.Errorf("no reconciler: %q", b)
	}
	send(t, m, NoticeMsg{Text: "focused worker t1"})
	if b := bar(m, 80); !strings.HasPrefix(b, "focused worker t1") || !strings.HasSuffix(b, "   v0.14.0") {
		t.Errorf("no reconciler, notice: %q", b)
	}

	// A confirmation hides it.
	m.ask("quit anyway?", nil)
	if b := bar(m, 80); strings.Contains(b, "v0.14.0") || !strings.HasPrefix(b, "quit anyway?") {
		t.Errorf("confirm: %q", b)
	}
}

// A blank line separates the header block from the content in every view, on a board of 12 lines
// or more; a shorter board gives the row to the content. Clicks still land on the row drawn.
func TestHeaderGap(t *testing.T) {
	second := func(m *Model) string {
		t.Helper()
		return strings.Split(ansi.Strip(m.Render()), "\n")[1]
	}
	views := []struct {
		name string
		open func(m *Model)
	}{
		{"attention", func(*Model) {}},
		{"kanban", onKanban},
		{"inbox", func(m *Model) { send(t, m, key("i")) }},
		{"job view", func(m *Model) { send(t, m, key("enter")) }},
	}
	for _, v := range views {
		m := inboxBoard(t, "rotor")
		send(t, m, tea.WindowSizeMsg{Width: 140, Height: minGapHeight})
		v.open(m)
		if l := second(m); strings.TrimSpace(l) != "" {
			t.Errorf("%s at height %d: line 2 is %q, want blank", v.name, minGapHeight, l)
		}
		send(t, m, tea.WindowSizeMsg{Width: 140, Height: minGapHeight - 1})
		if l := second(m); strings.TrimSpace(l) == "" {
			t.Errorf("%s at height %d: line 2 is blank", v.name, minGapHeight-1)
		}
	}
	// Under banners, the gap follows the last banner.
	m := newModel(nil, Options{ReadOnly: true, CoreErr: errors.New("no socket")})
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 20}, FilesMsg{Files: files()})
	lines := strings.Split(ansi.Strip(m.Render()), "\n")
	if !strings.Contains(lines[2], "CORE UNAVAILABLE") || strings.TrimSpace(lines[3]) != "" {
		t.Errorf("banners: gap not after the last banner:\n%s", strings.Join(lines[:5], "\n"))
	}

	// A click on an attention list row selects that job.
	m = inboxBoard(t, "rotor")
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 30})
	x, y := at(t, m, "Second draft", 0)
	click(t, m, x, y)
	if m.sel != ticket.JobID(2) {
		t.Errorf("attention row click: selected %s, want 00002", m.sel)
	}
	// A click on an inbox row selects that concern.
	send(t, m, key("i"))
	x, y = at(t, m, "Docs gap", 0)
	click(t, m, x, y)
	if m.sel != (ticket.ID{Job: 4, Number: 2}) {
		t.Errorf("inbox row click: selected %s, want 00004/02", m.sel)
	}
}

// With a newer release in the cache the status bar shows "0.5.0 → 0.6.0", the arrow part in the
// warning tone; a current, missing or dev build shows the version as before.
func TestStatusBarVersionBehind(t *testing.T) {
	bar := func(o Options) (string, string) {
		t.Helper()
		m := newModel(hctest.New(), o)
		send(t, m, tea.WindowSizeMsg{Width: 80, Height: 20}, FilesMsg{Files: files()})
		b := m.statusBar(80)
		if n := ansi.StringWidth(b); n != 80 {
			t.Errorf("status bar is %d cells, want 80: %q", n, ansi.Strip(b))
		}
		return b, ansi.Strip(b)
	}
	raw, b := bar(Options{Version: "0.5.0", Latest: "v0.6.0"})
	if !strings.HasSuffix(b, "0.5.0 → 0.6.0") {
		t.Errorf("behind: %q", b)
	}
	if !strings.Contains(raw, stWarn.Render(" → 0.6.0")) || !strings.Contains(raw, stDim.Render("0.5.0")) {
		t.Errorf("behind: the arrow part isn't in the warning tone: %q", raw)
	}
	if _, b := bar(Options{Version: "v0.5.0", Latest: "v0.6.0"}); !strings.HasSuffix(b, "v0.5.0 → v0.6.0") {
		t.Errorf("behind, v-prefixed: %q", b)
	}
	for _, o := range []Options{
		{Version: "0.5.0", Latest: "v0.5.0"},
		{Version: "0.6.1", Latest: "v0.6.0"},
		{Version: "0.5.0"},
		{Version: "dev-0123456789ab", Latest: "v0.6.0"},
	} {
		if _, b := bar(o); strings.Contains(b, "→") || !strings.HasSuffix(b, o.Version) {
			t.Errorf("%+v: %q", o, b)
		}
	}
}
