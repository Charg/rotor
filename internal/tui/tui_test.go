package tui

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/ticket"
)

var update = flag.Bool("update", false, "rewrite golden files")

var now = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)

// tk parses a ticket of feature f with the given frontmatter lines and body.
func tk(t *testing.T, f, n int, feature, title, status string, extra, body string) *ticket.Ticket {
	t.Helper()
	data := fmt.Sprintf("---\ntitle: %s\nstatus: %s\n%s---\n%s", title, status, extra, body)
	slug := strings.ReplaceAll(strings.ToLower(title), " ", "-")
	tt, err := ticket.Parse(ticket.ID{Feature: f, Number: n}, feature, slug,
		fmt.Sprintf("/repo/.scratch/%s-%05d/issues/%02d-%s.md", feature, f, n, slug), []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

// spec parses feature f's spec with the given frontmatter lines.
func spec(t *testing.T, f int, slug, fm string) *feature.Feature {
	t.Helper()
	dir := fmt.Sprintf("/repo/.scratch/%s-%05d", slug, f)
	ft, err := feature.Parse(f, slug, dir, dir+"/spec.md", []byte("---\n"+fm+"---\n# "+slug+"\n"), nil)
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
	case screenMsg, NoticeMsg, attachMsg:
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
	// Trailing padding is dropped so the files survive whitespace hooks; checkSize covers widths.
	lines := strings.Split(ansi.Strip(got), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	got = strings.Join(lines, "\n") + "\n"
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

// mixed is a board with a ticket in every status, two features and live workers in a fake core.
func mixed(t *testing.T) (*Model, *hctest.Fake) {
	t.Helper()
	ctx := t.Context()
	fake := hctest.New()
	worker := func(id, name string) string {
		term, err := fake.Run(ctx, hc.RunParams{Name: name, Labels: map[string]string{
			hc.LabelProject: "rotor", hc.LabelRole: "worker", hc.LabelTicket: id}})
		if err != nil {
			t.Fatal(err)
		}
		return term.Address
	}
	w3 := worker("00001/03", "rotor-00001-03")
	w4 := worker("00001/04", "rotor-00001-04")
	w5 := worker("00001/05", "rotor-00001-05")
	g6, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "rotor", hc.LabelRole: "grader", hc.LabelTicket: "00001/06"}})
	w9 := worker("00002/01", "rotor-00002-01")
	_ = fake.SetStatus(w3, &hc.Status{State: hc.StatusWorking, Msg: "editing"})
	_ = fake.SetStatus(w4, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedQuestion, Msg: "which colour?"})
	_ = fake.SetStatus(g6.Address, &hc.Status{State: hc.StatusWorking})
	_ = fake.Finish(w5, 1)
	_ = fake.SetScreen(w3, "\x1b[1mbuilding\x1b[0m\n  go test ./...\nok  internal/tui\n\n")

	ts := []*ticket.Ticket{
		tk(t, 1, 1, "rotor", "Ticket model", "done", "", fmt.Sprintf(body, "01")),
		tk(t, 1, 2, "rotor", "State machine", "done", "", fmt.Sprintf(body, "02")),
		tk(t, 1, 3, "rotor", "herdr client", "in-progress", "attempts: 1\nworker: "+w3+"\nbranch: feat/hc\n", fmt.Sprintf(body, "03")),
		tk(t, 1, 4, "rotor", "Dispatch and reap", "needs-input", "blocked_by: [\"02\"]\n", fmt.Sprintf(body, "04")+"\n## Question\n\nWhich colour should the board be?\n"),
		tk(t, 1, 5, "rotor", "Board TUI with a rather long title", "in-progress", "blocked_by: [\"03\"]\n", fmt.Sprintf(body, "05")),
		tk(t, 1, 6, "rotor", "Grading", "grading", "attempts: 2\n", fmt.Sprintf(body, "06")),
		tk(t, 1, 7, "rotor", "Reconciler", "ready", "blocked_by: [\"06\", \"08\"]\n", fmt.Sprintf(body, "07")),
		tk(t, 1, 8, "rotor", "Action keys", "ready", "blocked_by: [\"07\"]\n", fmt.Sprintf(body, "08")),
		tk(t, 1, 9, "rotor", "Escalations", "review", "pr: \"#42\"\n", fmt.Sprintf(body, "09")),
		tk(t, 1, 10, "rotor", "Init", "failed", "attempts: 3\n", fmt.Sprintf(body, "10")),
		tk(t, 1, 11, "rotor", "Doctor", "draft", "", fmt.Sprintf(body, "11")),
		tk(t, 2, 1, "docs", "Write the README", "in-progress", "worker: "+w9+"\n", fmt.Sprintf(body, "01")),
	}
	f := files(ts...)
	f.Features = map[int]*feature.Feature{
		1: spec(t, 1, "rotor", "status: in-progress\n"),
		2: spec(t, 2, "docs", "status: draft\n"),
	}
	f.Verdicts[ticket.ID{Feature: 1, Number: 9}] = Verdict{Verdict: "satisfied", Criteria: []Criterion{{Text: "it works", Met: true}}}
	f.Events = []events.Event{
		{TS: now.Add(-50 * time.Minute), Ticket: "00001/03", From: "ready", To: "in-progress", Actor: "rotor"},
		{TS: now.Add(-20 * time.Minute), Ticket: "00001/03", From: "in-progress", To: "grading", Actor: "worker"},
		{TS: now.Add(-10 * time.Minute), Ticket: "00001/03", From: "grading", To: "in-progress", Actor: "rotor", Detail: "needs_revision: add tests"},
	}

	m := newModel(fake, Options{})
	stream := fake.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	send(t, m, FilesMsg{Files: f})
	drain(t, m, stream)
	return m, fake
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
	// Select 03, the working ticket, so the detail pane reads its screen.
	send(t, m, key("right"))
	if m.sel.String() != "00001/03" {
		t.Fatalf("selected %s, want 00001/03", m.sel)
	}
	out := m.Render()
	checkSize(t, out, 160, 44)
	golden(t, "mixed", out)
}

func TestGoldenNarrow(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 80, Height: 30}, key("right"))
	out := m.Render()
	checkSize(t, out, 80, 30)
	golden(t, "narrow", out)
}

func TestGoldenBanners(t *testing.T) {
	m := newModel(nil, Options{ReadOnly: true, CoreErr: fmt.Errorf("%w: no socket", hc.ErrNoCore)})
	f := files(tk(t, 1, 1, "rotor", "Ticket model", "ready", "", fmt.Sprintf(body, "01")))
	f.Store.Problems = []ticket.Problem{{Path: "/repo/.scratch/rotor-00001/issues/02-bad.md", Err: errors.New("missing frontmatter")}}
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20}, FilesMsg{Files: f})
	out := m.Render()
	checkSize(t, out, 120, 20)
	golden(t, "banners", out)
}

func TestCoreDisconnectAndResync(t *testing.T) {
	m, fake := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "blocked (question)") || strings.Contains(out, "CORE UNAVAILABLE") {
		t.Fatalf("before disconnect: want live state and no banner:\n%s", out)
	}

	send(t, m, CoreMsg{Event: hc.Event{Kind: hc.EventDisconnected, Err: fmt.Errorf("%w: connection reset", hc.ErrNoCore)}})
	out := ansi.Strip(m.Render())
	if !strings.Contains(out, "CORE UNAVAILABLE") || !strings.Contains(out, "herdr-core is not running: connection reset") {
		t.Errorf("after disconnect: want the core banner:\n%s", out)
	}
	if !strings.Contains(out, "Dispatch and reap") || strings.Contains(out, "blocked (question)") {
		t.Errorf("after disconnect: want tickets from files and no stale live state:\n%s", out)
	}
	// Files keep flowing while the core is down.
	f := m.files
	f.Store = &ticket.Store{Root: "/repo", Tickets: append([]*ticket.Ticket{tk(t, 1, 12, "rotor", "Added offline", "ready", "", "")}, f.Store.Tickets...)}
	send(t, m, FilesMsg{Files: f})
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "Added offline") {
		t.Errorf("file update while core is down not shown:\n%s", out)
	}

	// The core changes while we're away; the resync snapshot is authoritative.
	ctx := t.Context()
	stream := fake.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	_ = fake.SetStatus("rotor-00001-04", &hc.Status{State: hc.StatusWorking})
	drain(t, m, stream) // snapshot taken before SetStatus, then the status event
	fake.Restart()
	drain(t, m, stream)
	out = ansi.Strip(m.Render())
	if strings.Contains(out, "CORE UNAVAILABLE") || !strings.Contains(out, "core: connected") {
		t.Errorf("after resync: want the banner cleared:\n%s", out)
	}
	if strings.Contains(out, "blocked (question)") {
		t.Errorf("after resync: 04 should be working now:\n%s", out)
	}
}

func TestWorkerMapping(t *testing.T) {
	ctx := t.Context()
	fake := hctest.New()
	labelled, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelTicket: "00001/01"}})
	grader, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelTicket: "00001/02", hc.LabelRole: hc.RoleGrader}})
	byAddr, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p"}})
	old, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelTicket: "00001/04"}})
	_ = fake.Finish(old.Address, 0)
	fresh, _ := fake.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "p", hc.LabelTicket: "00001/04"}})

	m := newModel(fake, Options{})
	s := fake.Subscribe(ctx, hc.SubscribeParams{})
	drain(t, m, s)
	for _, tc := range []struct {
		name   string
		t      *ticket.Ticket
		worker string
		grader string
	}{
		{"by label", tk(t, 1, 1, "f", "a", "in-progress", "", ""), labelled.Address, ""},
		{"grader is not the worker", tk(t, 1, 2, "f", "b", "grading", "", ""), "", grader.Address},
		{"worker field fallback", tk(t, 1, 3, "f", "c", "in-progress", "worker: "+byAddr.Address+"\n", ""), byAddr.Address, ""},
		{"live beats finished", tk(t, 1, 4, "f", "d", "in-progress", "", ""), fresh.Address, ""},
		{"worker field beats live", tk(t, 1, 4, "f", "d", "in-progress", "worker: "+old.Address+"\n", ""), old.Address, ""},
		{"none", tk(t, 1, 5, "f", "e", "ready", "worker: t99\n", ""), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, ok := m.worker(tc.t)
			if got := map[bool]string{true: w.Address}[ok]; got != tc.worker {
				t.Errorf("worker = %q, want %q", got, tc.worker)
			}
			g, ok := m.grader(tc.t)
			if got := map[bool]string{true: g.Address}[ok]; got != tc.grader {
				t.Errorf("grader = %q, want %q", got, tc.grader)
			}
		})
	}
}

func TestNavigationAndToggles(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	steps := []struct {
		keys string
		want string
	}{
		{"", "00001/07"},       // first ready ticket
		{"k", "00001"},         // up to its feature's header row
		{"jj", "00001/08"},     // down the column
		{"j", "00001"},         // runs on into in-progress, at the feature's header there
		{"j", "00001/03"},      // its first ticket
		{"jj", "00002"},        // the next feature's header
		{"j", "00002/01"},      // across features
		{">", "00001/04"},      // needs-input
		{">>>", "00001/10"},    // grading, review, failed (done is collapsed)
		{">", "00001/10"},      // stops at the last column
		{"d", "00001/10"},      // expanding done keeps the cursor
		{"<", "00001/01"},      // done is visitable now, same row
		{"b", "00001/01"},      // drafts shown
		{"<<<<<<", "00001/11"}, // draft is the first column
		{"b", "00001/07"},      // hiding drafts moves the cursor to the first ticket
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
	for _, r := range "readme" {
		send(t, m, key(string(r)))
	}
	send(t, m, key("enter"))
	out := ansi.Strip(m.Render())
	if !strings.Contains(out, "Write the README") || strings.Contains(out, "Dispatch and reap") {
		t.Errorf("filter: want only the README ticket:\n%s", out)
	}
	if m.sel.String() != "00002/01" {
		t.Errorf("filter: selected %s, want the only match", m.sel)
	}
	send(t, m, key("esc"))
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "Dispatch and reap") {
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
	next("initial load", title(ticket.ID{Feature: 1, Number: 1}, "One"))

	writeTicket(t, root, ".scratch/rotor-00001/issues/01-one.md", "One, edited", "in-progress")
	next("external edit", title(ticket.ID{Feature: 1, Number: 1}, "One, edited"))

	writeTicket(t, root, ".scratch/docs-00002/issues/01-new.md", "New feature", "draft")
	next("new feature directory", title(ticket.ID{Feature: 2, Number: 1}, "New feature"))

	if err := events.Append(root, events.Event{Ticket: "00001/01", From: "ready", To: "in-progress", Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	next("event log", func(f Files) bool { return len(f.Events) == 1 })
}

func TestLoadFilesSince(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, ".scratch/rotor-00001/issues/01-one.md", "One", "in-progress")
	writeTicket(t, root, ".scratch/rotor-00001/issues/02-two.md", "Two", "ready")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, e := range []events.Event{
		{TS: at, Ticket: "00001/01", From: "ready", To: "in-progress"},
		{TS: at.Add(time.Hour), Ticket: "00001/01", From: "in-progress", To: "grading"},
		{TS: at.Add(2 * time.Hour), Ticket: "00001/01", From: "grading", To: "in-progress"},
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
	if got := f.Since[ticket.ID{Feature: 1, Number: 1}]; !got.Equal(at.Add(2 * time.Hour)) {
		t.Errorf("since(01) = %v, want the last transition into in-progress", got)
	}
	if got := f.Since[ticket.ID{Feature: 1, Number: 2}]; got.IsZero() {
		t.Error("since(02): want the file's mtime")
	}
	if v := f.Verdicts[ticket.ID{Feature: 1, Number: 1}]; v.Verdict != "needs_revision" || len(v.Criteria) != 1 {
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
