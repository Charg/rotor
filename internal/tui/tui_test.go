package tui

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

var update = flag.Bool("update", false, "rewrite golden files")

var now = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)

// tk parses a ticket of job f with the given frontmatter lines and body.
func tk(t *testing.T, f, n int, job, title, status string, extra, body string) *ticket.Ticket {
	t.Helper()
	data := fmt.Sprintf("---\ntitle: %s\nstatus: %s\n%s---\n%s", title, status, extra, body)
	slug := strings.ReplaceAll(strings.ToLower(title), " ", "-")
	tt, err := ticket.Parse(ticket.ID{Job: f, Number: n}, job, slug,
		fmt.Sprintf("/repo/.scratch/%s-%05d/issues/%02d-%s.md", job, f, n, slug), []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

// spec parses job f's spec with the given frontmatter lines, title and tickets.
func spec(t *testing.T, f int, slug, title, fm string, tickets ...*ticket.Ticket) *job.Job {
	t.Helper()
	dir := fmt.Sprintf("/repo/.scratch/%s-%05d", slug, f)
	ft, err := job.Parse(f, slug, dir, dir+"/spec.md", []byte("---\n"+fm+"---\n# "+title+"\n"), tickets)
	if err != nil {
		t.Fatal(err)
	}
	return ft
}

func files(ts ...*ticket.Ticket) Files {
	f := Files{Store: &ticket.Store{Root: "/repo", Tickets: ts}, Verdicts: map[ticket.ID]Verdict{}, Since: map[ticket.ID]time.Time{}}
	for i, t := range ts {
		f.Since[t.ID] = now.Add(-time.Duration(i+1) * 7 * time.Minute)
	}
	return f
}

// settle runs cmd to completion and feeds back the screen reads, notices and attaches it produces.
// Timers (ticks, cursor blinks) are dropped without running: the tests drive time themselves.
// Everything else is waited for, so an action's notice has always landed when settle returns.
func settle(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil || timer(cmd) {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(settleTimeout):
		t.Fatalf("command %s did not finish within %s", cmdName(cmd), settleTimeout)
	}
	switch msg := msg.(type) {
	case screenMsg, NoticeMsg, attachMsg, reapMsg:
		_, next := m.Update(msg)
		settle(t, m, next)
	case tea.BatchMsg:
		for _, c := range msg {
			settle(t, m, c)
		}
	}
}

// settleTimeout bounds how long settle waits for a command. It is generous so a slow CI runner
// doesn't fail an action that is merely slow; a command that hits it is stuck.
const settleTimeout = 10 * time.Second

// timers are the closures behind tea.Tick and tea.Every (the board's clock) and the cursor's
// blink. They block until their timer fires, so settle never runs them. Match on the function a
// closure was declared in rather than the full name, which changes if the compiler inlines it.
var timers = []string{".Tick.func", ".Every.func", ".Blink.func"}

func timer(cmd tea.Cmd) bool {
	name := cmdName(cmd)
	for _, s := range timers {
		if strings.Contains(name, s) {
			return true
		}
	}
	return false
}

func cmdName(cmd tea.Cmd) string {
	return runtime.FuncForPC(reflect.ValueOf(cmd).Pointer()).Name()
}

func send(t *testing.T, m *Model, msgs ...tea.Msg) {
	t.Helper()
	for _, msg := range msgs {
		_, cmd := m.Update(msg)
		settle(t, m, cmd)
	}
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEsc}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "ctrl+s":
		return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

// drain feeds every event waiting on stream to m.
func drain(t *testing.T, m *Model, s hc.Stream) {
	t.Helper()
	for {
		select {
		case ev := <-s.Events():
			send(t, m, CoreMsg{Event: ev})
		default:
			return
		}
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	// Trailing padding and blank lines (an empty status bar) are dropped so the files survive
	// whitespace hooks; checkSize covers widths and heights.
	lines := strings.Split(ansi.Strip(got), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	got = strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs from golden (go test -update to accept):\n--- got\n%s--- want\n%s", name, got, want)
	}
}

func checkSize(t *testing.T, out string, w, h int) {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) != h {
		t.Errorf("rendered %d lines, want %d", len(lines), h)
	}
	for i, l := range lines {
		if n := ansi.StringWidth(l); n != w {
			t.Errorf("line %d is %d cells wide, want %d: %q", i, n, w, ansi.Strip(l))
		}
	}
}

// onKanban switches m to the kanban (v) with the cursor where the kanban puts it first.
func onKanban(m *Model) {
	m.kanban = true
	m.sel = ticket.ID{}
	m.fixSelection()
}

func newModel(api hc.API, opts Options) *Model {
	opts.Project, opts.Root, opts.MaxAttempts, opts.API = "rotor", "/repo", 3, api
	opts.Now = func() time.Time { return now }
	return New(opts)
}

const body = `
# %s

**What to build:** the thing, end to end.

## Acceptance criteria
- [ ] it works
`

// mixed is a board with a job in every status, each with done and to-do tickets, live workers
// and graders in a fake core.
func mixed(t *testing.T) (*Model, *hctest.Fake) {
	t.Helper()
	ctx := t.Context()
	fake := hctest.New()
	run := func(name string, labels map[string]string) string {
		labels[hc.LabelProject] = "rotor"
		term, err := fake.Run(ctx, hc.RunParams{Name: name, Labels: labels})
		if err != nil {
			t.Fatal(err)
		}
		return term.Address
	}
	worker := func(serial string) string {
		return run("rotor-"+serial, map[string]string{hc.LabelRole: hc.RoleWorker, hc.LabelJob: serial})
	}
	w1 := worker("00001")
	w3 := worker("00003")
	g41 := run("", map[string]string{hc.LabelRole: hc.RoleGrader, hc.LabelJob: "00004", hc.LabelGrades: "00004/01"})
	g42 := run("", map[string]string{hc.LabelRole: hc.RoleGrader, hc.LabelJob: "00004", hc.LabelGrades: "00004/02"})
	_ = fake.SetStatus(w1, &hc.Status{State: hc.StatusWorking, Msg: "editing"})
	_ = fake.SetStatus(w3, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedQuestion, Msg: "which colour?"})
	_ = fake.SetStatus(g41, &hc.Status{State: hc.StatusWorking})
	_ = fake.SetStatus(g42, &hc.Status{State: hc.StatusIdle})
	_ = fake.SetScreen(w1, "\x1b[1mbuilding\x1b[0m\n  go test ./...\nok  internal/tui\n\n")

	var all []*ticket.Ticket
	feat := func(serial int, slug, title, fm string, tickets ...[2]string) *job.Job {
		var ts []*ticket.Ticket
		for i, tc := range tickets {
			ts = append(ts, tk(t, serial, i+1, slug, tc[0], tc[1], "", fmt.Sprintf(body, fmt.Sprintf("%02d", i+1))))
		}
		all = append(all, ts...)
		return spec(t, serial, slug, title, fm, ts...)
	}
	jobs := []*job.Job{
		feat(1, "board", "Board shows features", "status: in-progress\nattempts: 1\nworker: "+w1+"\nbranch: rotor/00001-board\n",
			[2]string{"Feature record", "done"}, [2]string{"Ready a feature", "done"}, [2]string{"Feature cards", "ready"}, [2]string{"Feature keys", "ready"}),
		feat(2, "docs", "Write the docs", "status: draft\n",
			[2]string{"README", "draft"}, [2]string{"Usage", "done"}),
		feat(3, "ask", "Ask the human", "status: needs-input\nworker: "+w3+"\n",
			[2]string{"Record questions", "done"}, [2]string{"Relay answers", "ready"}),
		feat(4, "grade", "Grade per ticket", "status: grading\n",
			[2]string{"Combine verdicts", "done"}, [2]string{"Parallel graders", "ready"}),
		feat(5, "review", "One PR per feature", "status: merging\npr: \"#42\"\n",
			[2]string{"PR body", "done"}, [2]string{"Reap", "ready"}),
		feat(6, "shipped", "Shipped already", "status: done\n",
			[2]string{"First", "done"}, [2]string{"Second", "ready"}),
		feat(7, "broken", "Gave up", "status: failed\nattempts: 3\n",
			[2]string{"Tried", "done"}, [2]string{"Failed", "ready"}),
		feat(8, "next", "Waits on the board", "status: ready\nblocked_by: [\"00001\", \"00006\"]\n",
			[2]string{"Later", "ready"}, [2]string{"Earlier", "done"}),
	}
	q := jobs[2].Tickets[1]
	q.Body = append(q.Body, "\n## Question\n\nWhich colour should the board be?\n"...)
	f := files(all...)
	f.Jobs = map[int]*job.Job{}
	for i, ft := range jobs {
		f.Jobs[ft.Serial] = ft
		f.Since[ticket.JobID(ft.Serial)] = now.Add(-time.Duration(i+1) * 11 * time.Minute)
	}
	f.Verdicts[ticket.ID{Job: 4, Number: 1}] = Verdict{Verdict: "satisfied", Criteria: []Criterion{{Text: "it works", Met: true}}}
	f.Verdicts[ticket.ID{Job: 4, Number: 2}] = Verdict{Verdict: "needs_revision", Criteria: []Criterion{{Text: "it works", Met: true}, {Text: "graders run in parallel", Met: false}}}
	f.Events = []events.Event{
		{TS: now.Add(-50 * time.Minute), Ticket: "00001", From: "ready", To: "in-progress", Actor: "rotor"},
		{TS: now.Add(-40 * time.Minute), Ticket: "00001/01", From: "ready", To: "done", Actor: "worker"},
		{TS: now.Add(-20 * time.Minute), Ticket: "00001", From: "in-progress", To: "grading", Actor: "worker"},
		{TS: now.Add(-10 * time.Minute), Ticket: "00001", From: "grading", To: "in-progress", Actor: "rotor", Detail: "needs_revision: add tests"},
	}

	m := newModel(fake, Options{})
	stream := fake.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	send(t, m, FilesMsg{Files: f})
	drain(t, m, stream)
	return m, fake
}

// TestColumnsPlaceJobs checks that every job lands in its status's column with its tickets
// as a checklist, and that tickets get no cards of their own.
func TestColumnsPlaceJobs(t *testing.T) {
	m, _ := mixed(t)
	m.showDrafts, m.showDone = true, true
	got := map[ticket.Status][]string{}
	for _, c := range m.columns() {
		for _, cd := range c.cards {
			got[c.status] = append(got[c.status], cardID(cd).String())
		}
	}
	want := map[ticket.Status][]string{
		ticket.Draft:      {"00002"},
		ticket.Ready:      {"00008"},
		ticket.InProgress: {"00001"},
		ticket.NeedsInput: {"00003"},
		ticket.Grading:    {"00004"},
		ticket.Merging:    {"00005"},
		ticket.Done:       {"00006"},
		ticket.Failed:     {"00007"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("columns\n got %v\nwant %v", got, want)
	}
	// A card is two lines: its ticket progress, not its checklist.
	m.width = 200
	for _, ft := range m.files.Jobs {
		card := cardText(m, ft)
		if n := strings.Count(card, "\n"); n != 2 {
			t.Errorf("card %s has %d lines, want 2:\n%s", ft.ID(), n, card)
		}
		if want := fmt.Sprintf("%d/%d", ft.DoneTickets(), len(ft.Tickets)); !strings.Contains(card, want) {
			t.Errorf("card %s lacks its progress %q:\n%s", ft.ID(), want, card)
		}
		for _, tc := range ft.Tickets {
			if strings.Contains(card, tc.Title) {
				t.Errorf("card %s lists ticket %q:\n%s", ft.ID(), tc.Title, card)
			}
		}
	}
}

// cardText is f's card as plain text, each line ending in a newline.
func cardText(m *Model, f *job.Job) string {
	var b strings.Builder
	for _, l := range m.jobCard(f, 60) {
		b.WriteString(strings.TrimRight(ansi.Strip(l), " ") + "\n")
	}
	return b.String()
}

func TestJobCardState(t *testing.T) {
	m, _ := mixed(t)
	for serial, want := range map[int][]string{
		1: {"00001  Board shows features\n", "●●○○ 2/4 · 11m · try 1 · ● working"},
		3: {"●○ 1/2 · 33m · ◆ needs input"},
		4: {"● graders 1 working 1 idle"},
		5: {"00005  One PR per feature\n", "●○ 1/2 · 55m\n"},
		7: {"●○ 1/2 · 1h · try 3 · ✗ failed"},
		8: {"⧗ blocked by 00001\n"},
	} {
		card := cardText(m, m.files.Jobs[serial])
		for _, w := range want {
			if !strings.Contains(card, w) {
				t.Errorf("card %05d lacks %q:\n%s", serial, w, card)
			}
		}
		// The title line has the title, not the slug.
		if slug := m.files.Jobs[serial].Slug; strings.Contains(card, slug+"-") || strings.Contains(card, " "+slug+" ") {
			t.Errorf("card %05d shows its slug %q:\n%s", serial, slug, card)
		}
	}
	// No worker for an active job is worth showing; a done blocker isn't.
	ft := m.files.Jobs[7]
	ft.Status = ticket.InProgress
	if card := cardText(m, ft); !strings.Contains(card, "✗ no worker") {
		t.Errorf("active job without a worker:\n%s", card)
	}
	m.files.Jobs[1].Status = ticket.Done
	if card := cardText(m, m.files.Jobs[8]); strings.Contains(card, "blocked by") {
		t.Errorf("done blocker still shown:\n%s", card)
	}
	// A non-feature kind follows the title, muted.
	m.files.Jobs[5].Kind = job.KindChore
	if card := cardText(m, m.files.Jobs[5]); !strings.Contains(card, "00005  One PR per feature · chore\n") {
		t.Errorf("chore card lacks its kind:\n%s", card)
	}
	// A narrow card keeps its state and drops the try, then the dots, then the age.
	for w, want := range map[int]string{
		34: "●●○○ 2/4 · 11m · ● working",
		26: "2/4 · 11m · ● working",
		20: "2/4 · ● working",
		12: "● working",
	} {
		line := strings.TrimRight(ansi.Strip(m.jobCard(m.files.Jobs[1], w)[1]), " ")
		if line != " "+want {
			t.Errorf("width %d: %q, want %q", w, line, " "+want)
		}
	}
}

// A card for each state glyph: working, needs input, blocked, held and failed.
func TestGoldenCards(t *testing.T) {
	m, _ := mixed(t)
	m.files.Decision = &reconcile.Record{At: now, Checked: now, Waiting: []reconcile.Wait{{
		ID: ticket.JobID(2), Kind: reconcile.WaitOverlap, On: []ticket.ID{ticket.JobID(1)}, Reason: "touches overlap 00001",
	}}}
	m.sel = ticket.JobID(8)
	var b strings.Builder
	for _, serial := range []int{1, 3, 8, 2, 7} {
		for _, l := range m.jobCard(m.files.Jobs[serial], 48) {
			b.WriteString(l + "\n")
		}
		b.WriteString("\n")
	}
	golden(t, "cards", b.String())
}

// The selected card is a block on the surface, padding and all, across the card's width, in every
// theme (ansi, with no Surface, on bright black); the others have no background.
func TestJobCardSelected(t *testing.T) {
	m, _ := mixed(t)
	for _, tc := range []struct {
		th Theme
		bg string
	}{{slotTheme(), "\x1b[48;2;0;0;3m"}, {themeANSI, "\x1b[100m"}, {themeMocha, "\x1b[48;2;49;50;68m"}} {
		useTheme(t, tc.th)
		m.sel = ticket.JobID(1)
		for _, l := range m.jobCard(m.files.Jobs[1], 40) {
			if !strings.HasPrefix(l, tc.bg+" ") || ansi.StringWidth(l) != 40 {
				t.Errorf("%s: selected card line isn't a 40-cell block on the surface: %q", tc.th.Name, l)
			}
			// Every run of text after a reset gets the surface back, up to the last cell.
			for _, seg := range strings.Split(strings.TrimSuffix(l, "\x1b[m"), "\x1b[m")[1:] {
				if !strings.HasPrefix(seg, tc.bg) {
					t.Errorf("%s: selected card loses the surface: %q", tc.th.Name, l)
				}
			}
			if strings.Contains(l, "▌") {
				t.Errorf("%s: selected card has a bar: %q", tc.th.Name, l)
			}
		}
		for _, l := range m.jobCard(m.files.Jobs[3], 40) {
			if strings.Contains(l, "\x1b[4") || strings.Contains(l, "\x1b[10") {
				t.Errorf("%s: unselected card line has a background: %q", tc.th.Name, l)
			}
		}
	}
}

func TestJobDetail(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 50})
	for _, tc := range []struct {
		serial int
		want   []string
	}{
		{1, []string{"─ 00001  Board shows features ", " try 1/3 ─", "● in progress · 11m   worker t1 ● working",
			"Tickets  ✓ 01  ✓ 02  ○ 03 Feature cards  ○ 04 Feature keys",
			"Recent   10m  grading → in-progress   needs_revision: add tests", "40m  01 ready → done"}},
		{3, []string{"◆ needs input · 33m   worker t2 ◆ blocked (question)", "┃ Which colour should the board be?",
			"asked on 00003/02", "a answer · f focus"}},
		{4, []string{"graders 1 working 1 idle", "Verdict  01 ✓ satisfied 1/1  ·  02 ✗ needs_revision 1/2 · graders run in parallel"}},
		{5, []string{"PR #42"}},
		{7, []string{"✗ failed · 1h", "┃ failed", "R retry"}},
		{8, []string{"⧗ blocked by 00001 Board shows features · in-progress"}},
	} {
		m.sel = ticket.JobID(tc.serial)
		settle(t, m, m.readSelected())
		out := ansi.Strip(m.Render())
		if tc.serial == 8 && strings.Contains(out, "00006 Shipped") {
			t.Errorf("detail %05d lists a done blocker:\n%s", tc.serial, out)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("detail %05d lacks %q:\n%s", tc.serial, w, out)
			}
		}
	}
	// At most three recent events.
	m.sel = ticket.JobID(1)
	if out := ansi.Strip(m.Render()); strings.Contains(out, "50m  ready → in-progress") {
		t.Errorf("more than three recent events:\n%s", out)
	}
	// Expanded: the branch, every ticket and the full event list.
	send(t, m, key("tab"))
	out := ansi.Strip(m.Render())
	for _, w := range []string{"Branch   rotor/00001-board", "✓ 01 Feature record", "○ 03 Feature cards", "Events",
		"50m ago  job     ready→in-progress rotor"} {
		if !strings.Contains(out, w) {
			t.Errorf("expanded detail lacks %q:\n%s", w, out)
		}
	}
	// An answered question shows with its answer when expanded.
	f := m.files.Jobs[3]
	q := f.Tickets[1]
	q.Body = append(q.Body, "\n## Answer\n\nBlue.\n"...)
	m.sel = ticket.JobID(3)
	out = ansi.Strip(m.Render())
	for _, w := range []string{"question on 00003/02", "Which colour should the board be?", "answer", "Blue."} {
		if !strings.Contains(out, w) {
			t.Errorf("answered detail lacks %q:\n%s", w, out)
		}
	}
	if pane := strings.Join(paneLines(t, out, "─ 00003"), "\n"); strings.Contains(pane, "┃") {
		t.Errorf("answered question still in a callout:\n%s", pane)
	}
}

// detailBoard is a board on 00030, a chore waiting on its worker's question with a PR whose
// checks failed, its event log repeating the question.
func detailBoard(t *testing.T) *Model {
	t.Helper()
	question := "test-macos fails on one test, TestActionReapActiveForces. My guess is the temp dir differs on macOS: skip it there?"
	f := files()
	f.Jobs = map[int]*job.Job{30: spec(t, 30, "macos-ci", "CI runs the tests on macOS",
		"status: needs-input\nkind: chore\nattempts: 1\nbranch: rotor/00030-macos-ci\ntouches: [\".github/**\"]\npr: \""+prURLFor(67)+"\"\n")}
	f.Jobs[30].Body = append(f.Jobs[30].Body, "\n## Question\n\n"+question+"\n"...)
	f.Since[ticket.JobID(30)] = now.Add(-4 * time.Hour)
	f.Verdicts[ticket.JobID(30)] = Verdict{Verdict: "satisfied", Criteria: []Criterion{{Met: true}, {Met: true}, {Met: true}}}
	f.PRs = map[int]merge.PRSnapshot{30: {URL: prURLFor(67), State: merge.StateOpen, Mergeable: "MERGEABLE", MergeState: "BLOCKED",
		Base: "main", Head: "1aa532dfeedface", AutoMerge: true, CheckedAt: now.Add(-7 * time.Second), ChangedAt: now.Add(-time.Hour),
		Checks: merge.PRChecks{Passed: 5, Failed: 1, FailedNames: []string{"ci"}}}}
	f.Events = []events.Event{
		{TS: now.Add(-6 * time.Hour), Ticket: "00030", From: "ready", To: "in-progress", Actor: "rotor"},
		{TS: now.Add(-5 * time.Hour), Ticket: "00030", From: "in-progress", To: "grading", Actor: "worker"},
		{TS: now.Add(-5 * time.Hour), Ticket: "00030", From: "grading", To: "merging", Actor: "rotor"},
		{TS: now.Add(-4*time.Hour - time.Minute), Ticket: "00030", From: "merging", To: "in-progress", Actor: "rotor", Detail: "PR checks failed (ci), attempt 1/3"},
		{TS: now.Add(-4 * time.Hour), Ticket: "00030", From: "in-progress", To: "needs-input", Actor: "worker", Detail: question},
	}
	m := newModel(hctest.New(), Options{})
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 24}, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	return m
}

// A job waiting on a person leads its pane with a callout: a title line, a status line, the
// callout, the tickets and verdict, then at most three recent events that don't repeat it.
func TestGoldenDetailCallout(t *testing.T) {
	m := detailBoard(t)
	out := m.Render()
	checkSize(t, out, 140, 24)
	golden(t, "detail_callout", out)
	plain := ansi.Strip(out)
	_, pane, _ := strings.Cut(plain, "─ 00030  CI runs the tests on macOS")
	for _, w := range []string{"chore · try 1/3 ─", "◆ needs input · 4h", "PR #67 ✗ tests failed: ci · auto-merge",
		"┃ test-macos fails on one test", "a answer · o open PR", "Tickets  none", "Verdict  ✓ satisfied 3/3",
		"Recent   4h   merging → in-progress   PR checks failed (ci), attempt 1/3"} {
		if !strings.Contains(pane, w) {
			t.Errorf("pane lacks %q:\n%s", w, pane)
		}
	}
	// The question is in the callout once, not again in the events.
	if n := strings.Count(pane, "TestActionReapActiveForces"); n != 1 {
		t.Errorf("question shown %d times, want once:\n%s", n, pane)
	}
	if strings.Contains(pane, "in-progress → needs-input") {
		t.Errorf("recent events repeat the callout:\n%s", pane)
	}
	if n := strings.Count(pane, " → "); n > recentEvents {
		t.Errorf("%d recent events, want at most %d:\n%s", n, recentEvents, pane)
	}
	// The callout's keys are clickable.
	x, y := at(t, m, "o open PR", 0)
	click(t, m, x, y)
	if m.notice == "" {
		t.Error("clicking o open PR in the callout did nothing")
	}
}

// tab expands the pane: branch, base and head, when the PR was checked, and every event.
func TestGoldenDetailExpanded(t *testing.T) {
	m := detailBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 40}, key("tab"))
	out := m.Render()
	checkSize(t, out, 140, 40)
	golden(t, "detail_expanded", out)
	plain := ansi.Strip(out)
	for _, w := range []string{"Branch   rotor/00030-macos-ci", "base main · head 1aa532d", "checked 7s ago", "Events",
		"6h ago  job     ready→in-progress rotor", "5h ago  job     grading→merging rotor"} {
		if !strings.Contains(plain, w) {
			t.Errorf("expanded pane lacks %q:\n%s", w, plain)
		}
	}
}

// A job nothing waits on a person for has no callout.
func TestGoldenDetailNoCallout(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m.sel = ticket.JobID(4)
	out := m.Render()
	golden(t, "detail_no_callout", out)
	if pane := strings.Join(paneLines(t, out, "─ 00004"), "\n"); strings.Contains(pane, "┃") {
		t.Errorf("grading job has a callout:\n%s", pane)
	}
}

// paneLines are the lines of the detail pane whose title starts with title, from the column the
// title is at: the right of the attention list, or under the board at column 0. The footer and
// status bar are left out.
func paneLines(t *testing.T, out, title string) []string {
	t.Helper()
	lines := strings.Split(ansi.Strip(out), "\n")
	for i, l := range lines {
		if before, _, ok := strings.Cut(l, title); ok {
			col := ansi.StringWidth(before)
			var pane []string
			for _, pl := range lines[i+1 : len(lines)-2] {
				pane = append(pane, ansi.Cut(pl, col, ansi.StringWidth(pl)))
			}
			return pane
		}
	}
	t.Fatalf("no detail pane:\n%s", strings.Join(lines, "\n"))
	return nil
}

// The worker's screen is hidden until s shows it in a titled border: under the detail body in the
// pane right of the attention list, and beside it on the kanban; s again hides it.
func TestScreenToggle(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 44})
	m.sel = ticket.JobID(1)
	pane := func() []string { return paneLines(t, m.Render(), "─ 00001") }
	// By default: no screen, and the body spans the full width.
	for _, l := range pane() {
		if strings.ContainsAny(l, "│╭╰") || strings.Contains(l, "building") {
			t.Errorf("screen shown by default: %q", l)
		}
	}
	if got := strings.Join(pane(), "\n"); !strings.Contains(got, "Tickets  ✓ 01  ✓ 02  ○ 03 Feature cards  ○ 04 Feature keys") {
		t.Errorf("body not at full width:\n%s", got)
	}

	send(t, m, key("s"))
	out := m.Render()
	checkSize(t, out, 160, 44)
	golden(t, "screen", out)
	got := strings.Join(pane(), "\n")
	for _, w := range []string{"╭─ screen · t1 ─", "│building", "│ok  internal/tui", "╰─"} {
		if !strings.Contains(got, w) {
			t.Errorf("screen pane lacks %q:\n%s", w, got)
		}
	}
	// On the right the box is under the body, as wide as the pane.
	p := pane()
	body := slices.IndexFunc(p, func(l string) bool { return strings.HasPrefix(l, "Tickets") })
	box := slices.IndexFunc(p, func(l string) bool { return strings.HasPrefix(l, "╭─ screen") })
	if body < 0 || box <= body || strings.Contains(p[body], "│") {
		t.Errorf("screen not under the body:\n%s", got)
	}
	if bw, pw := ansi.StringWidth(strings.TrimRight(p[box], " ")), 160-listWidth(160)-paneGap; bw != pw {
		t.Errorf("screen box is %d wide, want the pane's %d", bw, pw)
	}
	// The kanban keeps it beside the body.
	send(t, m, key("v"))
	golden(t, "screen_kanban", m.Render())
	if got := strings.Join(pane(), "\n"); !strings.Contains(got, "Tickets  ✓ 01  ✓ 02  ○ 03 Feature cards") ||
		!strings.Contains(got, "│building") {
		t.Errorf("kanban screen:\n%s", got)
	}
	send(t, m, key("v"))
	// Narrow: under the body.
	send(t, m, tea.WindowSizeMsg{Width: 80, Height: 34})
	out = m.Render()
	checkSize(t, out, 80, 34)
	golden(t, "screen_narrow", out)
	if !strings.Contains(ansi.Strip(out), "╭─ screen · t1 ─") {
		t.Errorf("narrow pane lacks the screen:\n%s", ansi.Strip(out))
	}

	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 44}, key("s"))
	if strings.Contains(strings.Join(pane(), "\n"), "screen · ") {
		t.Errorf("s again: screen still shown:\n%s", ansi.Strip(m.Render()))
	}
}

func TestGoldenEmpty(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{{"empty", 140, 30}, {"empty_narrow", 80, 24}} {
		t.Run(tc.name, func(t *testing.T) {
			m := newModel(hctest.New(), Options{})
			send(t, m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h}, FilesMsg{Files: files()},
				CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
			out := m.Render()
			checkSize(t, out, tc.w, tc.h)
			golden(t, tc.name, out)
		})
	}
}

func TestGoldenMixed(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 44})
	onKanban(m)
	// Select 00001, the working job, so the detail pane reads its screen.
	send(t, m, key("right"))
	if m.sel.String() != "00001" {
		t.Fatalf("selected %s, want 00001", m.sel)
	}
	out := m.Render()
	checkSize(t, out, 160, 44)
	golden(t, "mixed", out)
}

func TestGoldenNarrow(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 80, Height: 30})
	onKanban(m)
	send(t, m, key("right"))
	out := m.Render()
	checkSize(t, out, 80, 30)
	golden(t, "narrow", out)
}

func TestGoldenBanners(t *testing.T) {
	m := newModel(nil, Options{Project: "rotor", Version: "0.3.0", ReadOnly: true, CoreErr: fmt.Errorf("%w: no socket", hc.ErrNoCore)})
	tc := tk(t, 1, 1, "rotor", "Ticket model", "ready", "", fmt.Sprintf(body, "01"))
	f := files(tc)
	f.Jobs = map[int]*job.Job{1: spec(t, 1, "rotor", "Feature model", "status: ready\n", tc)}
	f.Since[ticket.JobID(1)] = now.Add(-7 * time.Minute)
	f.Store.Problems = []ticket.Problem{{Path: "/repo/.scratch/rotor-00001/issues/02-bad.md", Err: errors.New("missing frontmatter")}}
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20}, FilesMsg{Files: f})
	out := m.Render()
	checkSize(t, out, 120, 20)
	golden(t, "banners", out)
}

func TestCoreDisconnectAndResync(t *testing.T) {
	m, fake := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	m.sel = ticket.JobID(3) // its detail shows its worker's live state
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "blocked (question)") || strings.Contains(out, "CORE UNAVAILABLE") {
		t.Fatalf("before disconnect: want live state and no banner:\n%s", out)
	}

	send(t, m, CoreMsg{Event: hc.Event{Kind: hc.EventDisconnected, Err: fmt.Errorf("%w: connection reset", hc.ErrNoCore)}})
	out := ansi.Strip(m.Render())
	if !strings.Contains(out, "CORE UNAVAILABLE") || !strings.Contains(out, "herdr-core is not running: connection reset") {
		t.Errorf("after disconnect: want the core banner:\n%s", out)
	}
	if !strings.Contains(out, "Ask the human") || strings.Contains(out, "blocked (question)") {
		t.Errorf("after disconnect: want features from files and no stale live state:\n%s", out)
	}
	// Files keep flowing while the core is down.
	f := m.files
	f.Jobs = maps.Clone(f.Jobs)
	f.Jobs[10] = spec(t, 10, "offline", "Added offline", "status: in-progress\n")
	send(t, m, FilesMsg{Files: f})
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "00010  Added") {
		t.Errorf("file update while core is down not shown:\n%s", out)
	}

	// The core changes while we're away; the resync snapshot is authoritative.
	ctx := t.Context()
	stream := fake.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	_ = fake.SetStatus("rotor-00003", &hc.Status{State: hc.StatusWorking})
	drain(t, m, stream) // snapshot taken before SetStatus, then the status event
	fake.Restart()
	drain(t, m, stream)
	out = ansi.Strip(m.Render())
	if strings.Contains(out, "CORE UNAVAILABLE") || !strings.Contains(out, "● core") {
		t.Errorf("after resync: want the banner cleared:\n%s", out)
	}
	if strings.Contains(out, "blocked (question)") {
		t.Errorf("after resync: 00003 should be working now:\n%s", out)
	}
}

func TestWorkerMapping(t *testing.T) {
	ctx := t.Context()
	fake := hctest.New()
	labelled, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelJob: "00001"}})
	byAddr, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p"}})
	old, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelJob: "00004"}})
	_ = fake.Finish(old.Address, 0)
	fresh, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelJob: "00004"}})
	// A grader carries its job but is never the job's worker.
	grader, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelJob: "00002",
		hc.LabelGrades: "00002/01", hc.LabelRole: hc.RoleGrader}})

	m := newModel(fake, Options{})
	s := fake.Subscribe(ctx, hc.SubscribeParams{})
	drain(t, m, s)
	for _, tc := range []struct {
		name    string
		f       *job.Job
		worker  string
		graders []string
	}{
		{"by label", spec(t, 1, "a", "A", "status: in-progress\n"), labelled.Address, nil},
		{"grader is not the worker", spec(t, 2, "b", "B", "status: grading\n", tk(t, 2, 1, "b", "one", "done", "", "")), "", []string{grader.Address}},
		{"worker field fallback", spec(t, 3, "c", "C", "status: in-progress\nworker: "+byAddr.Address+"\n"), byAddr.Address, nil},
		{"live beats finished", spec(t, 4, "d", "D", "status: in-progress\n"), fresh.Address, nil},
		{"worker field beats live", spec(t, 4, "d", "D", "status: in-progress\nworker: "+old.Address+"\n"), old.Address, nil},
		{"none", spec(t, 5, "e", "E", "status: ready\nworker: t99\n"), "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, ok := m.jobWorker(tc.f)
			if got := map[bool]string{true: w.Address}[ok]; got != tc.worker {
				t.Errorf("worker = %q, want %q", got, tc.worker)
			}
			var graders []string
			for _, g := range m.jobGraders(tc.f) {
				graders = append(graders, g.Address)
			}
			if !reflect.DeepEqual(graders, tc.graders) {
				t.Errorf("graders = %q, want %q", graders, tc.graders)
			}
		})
	}
}

// Board refuses to start, naming them, while tickets are still in the per-ticket lifecycle.
func TestBoardRefusesLegacyTickets(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, ".scratch/rotor-00001/issues/01-one.md", "One", "done")
	writeTicket(t, root, ".scratch/rotor-00001/issues/02-two.md", "Two", "in-progress")
	err := Board(t.Context(), config.Default(root), "dev")
	legacy, ok := errors.AsType[*ticket.LegacyError](err)
	if !ok {
		t.Fatalf("Board = %v, want a *ticket.LegacyError", err)
	}
	if len(legacy.Tickets) != 1 || legacy.Tickets[0].ID != (ticket.ID{Job: 1, Number: 2}) {
		t.Errorf("legacy tickets %v", legacy.Tickets)
	}
	if !strings.Contains(err.Error(), "00001/02 (in-progress)") {
		t.Errorf("error doesn't name the ticket: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".rotor", "lock")); statErr == nil {
		t.Error("refused board took the lock")
	}
}

func TestNavigationAndToggles(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	onKanban(m)
	steps := []struct {
		keys string
		want string
	}{
		{"", "00008"},       // the first card: the ready feature
		{"k", "00008"},      // stays at the top
		{"j", "00001"},      // runs on into in-progress
		{"j", "00003"},      // needs-input
		{">", "00004"},      // grading
		{">", "00005"},      // review
		{">", "00007"},      // failed (done is collapsed), keeping the row where it can
		{">", "00007"},      // stops at the last column
		{"d", "00007"},      // expanding done keeps the cursor
		{"<", "00006"},      // done is visitable now
		{"b", "00006"},      // drafts shown
		{"<<<<<<", "00002"}, // draft is the first column
		{"b", "00008"},      // hiding drafts moves the cursor to the first card
	}
	// > and < stand for the right and left arrows.
	arrows := map[rune]string{'>': "right", '<': "left"}
	for _, s := range steps {
		for _, k := range s.keys {
			send(t, m, key(cmp.Or(arrows[k], string(k))))
		}
		if m.sel.String() != s.want {
			t.Fatalf("after %q: selected %s, want %s", s.keys, m.sel, s.want)
		}
	}
}

func TestFilter(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40}, key("/"))
	// A job matches on its tickets too.
	for _, r := range "relay" {
		send(t, m, key(string(r)))
	}
	send(t, m, key("enter"))
	out := ansi.Strip(m.Render())
	if !strings.Contains(out, "Ask the human") || strings.Contains(out, "Board shows") {
		t.Errorf("filter: want only job 00003:\n%s", out)
	}
	if m.sel.String() != "00003" {
		t.Errorf("filter: selected %s, want the only match", m.sel)
	}
	send(t, m, key("esc"))
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "Board shows") {
		t.Errorf("esc: want the filter cleared:\n%s", out)
	}
}

func TestQuit(t *testing.T) {
	m := newModel(nil, Options{})
	_, cmd := m.Update(key("q"))
	if cmd == nil {
		t.Fatal("q: no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("q: want tea.Quit")
	}
}

func TestScroll(t *testing.T) {
	var blocks []block
	for i := range 10 {
		blocks = append(blocks, block{lines: []string{fmt.Sprint(i)}, sel: i == 8})
	}
	got := ansi.Strip(strings.Join(scroll(blocks, 5), ","))
	if want := "↑ 6 more,6,7,8,9"; got != want {
		t.Errorf("scroll to 8 = %q, want %q", got, want)
	}
	blocks[8].sel, blocks[0].sel = false, true
	got = ansi.Strip(strings.Join(scroll(blocks, 5), ","))
	if want := "0,1,2,3,↓ 6 more"; got != want {
		t.Errorf("scroll to 0 = %q, want %q", got, want)
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second: "0s", 45 * time.Second: "45s", 12 * time.Minute: "12m", 3 * time.Hour: "3h",
		47 * time.Hour: "47h", 72 * time.Hour: "3d",
	} {
		if got := age(d); got != want {
			t.Errorf("age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestSection(t *testing.T) {
	b := []byte("# t\n\nintro\n\n## Question\n\nfirst?\n\n## Answer\n\nyes\n\n## Question\n\nsecond?\n")
	if got := section(b, "Question"); got != "second?" {
		t.Errorf("Question = %q, want the last one", got)
	}
	if got := section(b, "Answer"); got != "yes" {
		t.Errorf("Answer = %q", got)
	}
	if got := strings.Join(summary(b), "|"); got != "intro" {
		t.Errorf("summary = %q", got)
	}
}

func writeTicket(t *testing.T, root, rel, title, status string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fmt.Appendf(nil, "---\ntitle: %s\nstatus: %s\n---\n", title, status), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWatchFiles(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, ".scratch/rotor-00001/issues/01-one.md", "One", "ready")
	ctx, cancel := context.WithCancel(t.Context())
	msgs := make(chan tea.Msg, 16)
	done := make(chan struct{})
	go func() {
		WatchFiles(root)(ctx, func(m tea.Msg) { msgs <- m })
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })

	next := func(what string, ok func(Files) bool) {
		t.Helper()
		deadline := time.After(time.Second)
		for {
			select {
			case msg := <-msgs:
				fm, isFiles := msg.(FilesMsg)
				if isFiles && fm.Err == nil && ok(fm.Files) {
					return
				}
			case <-deadline:
				t.Fatalf("%s: not seen within 1s", what)
			}
		}
	}
	title := func(id ticket.ID, want string) func(Files) bool {
		return func(f Files) bool { tt := f.Store.Get(id); return tt != nil && tt.Title == want }
	}
	next("initial load", title(ticket.ID{Job: 1, Number: 1}, "One"))

	writeTicket(t, root, ".scratch/rotor-00001/issues/01-one.md", "One, edited", "done")
	next("external edit", title(ticket.ID{Job: 1, Number: 1}, "One, edited"))

	writeTicket(t, root, ".scratch/docs-00002/issues/01-new.md", "New feature", "draft")
	next("new feature directory", title(ticket.ID{Job: 2, Number: 1}, "New feature"))

	if err := events.Append(root, events.Event{Ticket: "00001/01", From: "ready", To: "done", Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	next("event log", func(f Files) bool { return len(f.Events) == 1 })

	// rotor pause from another process: the board sees the flag.
	if _, err := action.Pause(root, "chris", now); err != nil {
		t.Fatal(err)
	}
	next("pause", func(f Files) bool { return f.Paused != nil && f.Paused.By == "chris" })
	if _, err := action.Resume(root, "chris", now); err != nil {
		t.Fatal(err)
	}
	next("resume", func(f Files) bool { return f.Paused == nil })
}

func TestLoadFilesSince(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, ".scratch/rotor-00001/issues/01-one.md", "One", "done")
	writeTicket(t, root, ".scratch/rotor-00001/issues/02-two.md", "Two", "ready")
	testutil.WriteFile(t, root, ".scratch/feat-00002/spec.md", "---\nstatus: in-progress\n---\n# Feat\n")
	testutil.WriteFile(t, root, ".scratch/other-00003/spec.md", "---\nstatus: ready\n---\n# Other\n")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, e := range []events.Event{
		{TS: at, Ticket: "00002", From: "ready", To: "in-progress"},
		{TS: at.Add(time.Hour), Ticket: "00003", From: "draft", To: "in-progress"},
		{TS: at, Ticket: "00001/01", From: "ready", To: "done"},
		{TS: at.Add(time.Hour), Ticket: "00001/01", From: "done", To: "ready"},
		{TS: at.Add(2 * time.Hour), Ticket: "00001/01", From: "ready", To: "done"},
	} {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, VerdictDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, VerdictDir, "00001-01.json"), []byte(`{"verdict":"needs_revision","criteria":[{"text":"x","met":false}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := LoadFiles(root)
	if err != nil || f.Err != nil {
		t.Fatalf("LoadFiles: %v / %v", err, f.Err)
	}
	if got := f.Since[ticket.ID{Job: 1, Number: 1}]; !got.Equal(at.Add(2 * time.Hour)) {
		t.Errorf("since(01) = %v, want the last transition into done", got)
	}
	if got := f.Since[ticket.ID{Job: 1, Number: 2}]; got.IsZero() {
		t.Error("since(02): want the file's mtime")
	}
	if got := f.Since[ticket.JobID(2)]; !got.Equal(at) {
		t.Errorf("since(00002) = %v, want its transition into in-progress", got)
	}
	if got := f.Since[ticket.JobID(3)]; got.IsZero() || got.Equal(at.Add(time.Hour)) {
		t.Errorf("since(00003) = %v, want the spec's mtime: the event is not into its status", got)
	}
	if v := f.Verdicts[ticket.ID{Job: 1, Number: 1}]; v.Verdict != "needs_revision" || len(v.Criteria) != 1 {
		t.Errorf("verdict = %+v", v)
	}
}

func TestRelevant(t *testing.T) {
	for p, want := range map[string]bool{
		"/r/.scratch":                        true,
		"/r/.scratch/f-00001/issues/01-a.md": true,
		"/r/.rotor":                          true,
		"/r/.rotor/events.jsonl":             true,
		"/r/.rotor/escalations.jsonl":        true,
		"/r/.rotor/verdicts/00001-01.json":   true,
		"/r/.rotor/paused":                   true,
		"/r/.rotor/reconcile/last.json":      true,
		"/r/.rotor/lock":                     false,
		"/r/.rotor/results/00001-01.md":      false,
		"/r/README.md":                       false,
		"/r/.git/index":                      false,
	} {
		if got := relevant("/r", p); got != want {
			t.Errorf("relevant(%s) = %v, want %v", p, got, want)
		}
	}
}

// The inbox is a view, not a column: i (or the header's badge) lists one card per open concern,
// naming the job that raised it, and esc returns to the board where it was. The inbox job has
// no card, and resolved concerns don't show.
func TestInboxView(t *testing.T) {
	feat := spec(t, 1, "rotor", "Dispatch features", "status: in-progress\n", tk(t, 1, 1, "rotor", "A", "ready", "", ""))
	c1 := tk(t, 2, 1, "inbox", "Flaky lock test", "draft", "raised_by: \"00001/01\"\nraised_branch: \"rotor/00001\"\n", "")
	c2 := tk(t, 2, 2, "inbox", "Docs gap", "draft", "", "")
	c3 := tk(t, 2, 3, "inbox", "Old one", "done", "raised_by: \"00001\"\n", "")
	inbox := spec(t, 2, "inbox", "Concern inbox", "status: draft\nkind: inbox\n", c1, c2, c3)
	f := files(append(slices.Clone(feat.Tickets), c1, c2, c3)...)
	f.Jobs = map[int]*job.Job{1: feat, 2: inbox}
	m := newModel(hctest.New(), Options{})
	send(t, m, FilesMsg{Files: f}, tea.WindowSizeMsg{Width: 200, Height: 30})
	m.showDrafts, m.showDone = true, true

	for _, c := range m.columns() {
		for _, f := range c.cards {
			if f.Serial == 2 {
				t.Errorf("%s column has the inbox's card", c.title())
			}
		}
	}
	board := ansi.Strip(m.Render())
	if strings.Contains(board, "INBOX") || !strings.Contains(strings.Split(board, "\n")[0], "✉ 2") {
		t.Errorf("board shows an inbox column, or no badge:\n%s", board)
	}
	card := ansi.Strip(strings.Join(m.concernCard(c1, 60), "\n"))
	if !strings.Contains(card, "00002/01 Flaky lock test") || !strings.Contains(card, "from 00001/01 Dispatch features") {
		t.Errorf("card:\n%s", card)
	}
	if card := ansi.Strip(strings.Join(m.concernCard(c2, 60), "\n")); !strings.Contains(card, "from a person") {
		t.Errorf("card:\n%s", card)
	}

	send(t, m, key("i"))
	if !m.inboxOpen || m.sel != c1.ID {
		t.Fatalf("after i: open %v, selected %s", m.inboxOpen, m.sel)
	}
	out := m.Render()
	checkSize(t, out, 200, 30)
	golden(t, "inbox", out)
	send(t, m, key("down"))
	if m.sel != c2.ID {
		t.Errorf("down: selected %s", m.sel)
	}

	// A selected concern offers no action keys, and refuses them.
	if hints := m.actionHints(); len(hints) != 0 {
		t.Errorf("hints %q", hints)
	}
	send(t, m, key("r"))
	if !m.noticeErr || !strings.Contains(m.notice, "00002/02 is a concern: resolve it with rotor concern resolve") {
		t.Errorf("notice %q", m.notice)
	}
	// enter opens the concern in the job view; esc comes back to the inbox, then to the board.
	send(t, m, key("enter"))
	if m.viewing != 2 || m.viewIdx != 2 {
		t.Errorf("enter: viewing %d at %d", m.viewing, m.viewIdx)
	}
	send(t, m, key("esc"))
	if m.viewing != 0 || !m.inboxOpen {
		t.Errorf("esc from the job view: viewing %d, inbox open %v", m.viewing, m.inboxOpen)
	}
	send(t, m, key("esc"))
	if m.inboxOpen || m.sel != ticket.JobID(1) {
		t.Errorf("esc from the inbox: open %v, selected %s", m.inboxOpen, m.sel)
	}

	// The header's badge opens it too.
	x, y := at(t, m, "✉ 2", 0)
	click(t, m, x, y)
	if !m.inboxOpen {
		t.Error("badge click: inbox closed")
	}
	send(t, m, key("i"))

	// The narrow layout points to i.
	send(t, m, tea.WindowSizeMsg{Width: 80, Height: 30})
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "Inbox 2  (i to open)") {
		t.Errorf("narrow layout lacks the inbox line:\n%s", out)
	}
	x, y = at(t, m, "Inbox 2", 0)
	click(t, m, x, y)
	if !m.inboxOpen {
		t.Error("narrow inbox line click: inbox closed")
	}

	// With no open concerns there is no badge, and i says so.
	m2 := newModel(hctest.New(), Options{})
	send(t, m2, FilesMsg{Files: f}, tea.WindowSizeMsg{Width: 200, Height: 30})
	m2.files.Jobs = map[int]*job.Job{1: feat}
	if out := ansi.Strip(m2.Render()); strings.Contains(out, "✉") {
		t.Errorf("badge without concerns:\n%s", out)
	}
	send(t, m2, key("i"))
	if m2.inboxOpen || m2.notice != "no open concerns" {
		t.Errorf("i without concerns: open %v, notice %q", m2.inboxOpen, m2.notice)
	}
}

// Consecutive columns without cards share one strip naming each with its count; the columns with
// cards share the width, and ←→ skips the strip.
func TestColumnStrip(t *testing.T) {
	jobs := map[int]*job.Job{}
	var all []*ticket.Ticket
	for _, j := range []struct {
		n      int
		status string
	}{{1, "ready"}, {2, "in-progress"}, {3, "in-progress"}, {4, "failed"}} {
		tc := tk(t, j.n, 1, "j", fmt.Sprintf("Job %d", j.n), "ready", "", "")
		jobs[j.n] = spec(t, j.n, "j", fmt.Sprintf("Job %d", j.n), "status: "+j.status+"\n", tc)
		all = append(all, tc)
	}
	f := files(all...)
	f.Jobs = map[int]*job.Job{1: jobs[1], 2: jobs[2], 3: jobs[3]}
	m := newModel(hctest.New(), Options{})
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 20}, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	onKanban(m)
	out := m.Render()
	checkSize(t, out, 160, 20)
	golden(t, "strip", out)
	lines := strings.Split(ansi.Strip(out), "\n")
	head := lines[2]
	strip := strings.Join([]string{lines[2][strings.LastIndex(lines[2], "│"):], lines[3], lines[4]}, " ")
	if n := strings.Count(head, "│"); n != 2 || !strings.Contains(head, "needs-input 0 · grading 0") {
		t.Errorf("want two wide columns and one strip:\n%s", head)
	}
	for _, want := range []string{"review 0", "merging 0", "done 0 (d)", "failed 0"} {
		if !strings.Contains(strip, want) {
			t.Errorf("strip lacks %q:\n%s", want, strings.Join(lines[2:5], "\n"))
		}
	}

	// With a failed job the strip stops before FAILED; → from IN-PROGRESS jumps over it.
	m.files.Jobs[4] = jobs[4]
	m.sel = ticket.JobID(2)
	send(t, m, key("right"))
	if m.sel != ticket.JobID(4) {
		t.Errorf("right from in-progress: selected %s, want 00004", m.sel)
	}
	send(t, m, key("left"))
	if m.sel != ticket.JobID(2) {
		t.Errorf("left from failed: selected %s, want 00002", m.sel)
	}
	// A click on the strip's done heading shows the done column; the wheel over a column still
	// lands in it.
	x, y := at(t, m, "done 0", 0)
	for _, h := range m.hits {
		if h.t.kind == hitHeader {
			t.Logf("%+v", h)
		}
	}
	t.Logf("x %d y %d", x, y)
	click(t, m, x, y)
	if !m.showDone {
		t.Error("strip done click: done still collapsed")
	}
	x, y = at(t, m, "IN-PROGRESS", 0)
	m.sel = ticket.JobID(1)
	wheel(t, m, x+2, y+3, true)
	if m.sel != ticket.JobID(2) {
		t.Errorf("wheel over in-progress: selected %s", m.sel)
	}
	// Narrow, the strip wraps its headings onto more lines.
	send(t, m, tea.WindowSizeMsg{Width: 112, Height: 20})
	out = m.Render()
	checkSize(t, out, 112, 20)
	golden(t, "strip_narrow", out)
}
