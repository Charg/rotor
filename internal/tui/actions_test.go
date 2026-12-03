package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// actionBoard is a board on a real main checkout: a draft (01), an in-progress ticket (02) and a
// needs-input one (04) whose workers are in a fake core, a failed one (05) and one in review (06).
type actionBoard struct {
	*Model
	root   string
	core   *hctest.Fake
	app    *apptest.Fake
	w2, w4 string
}

func newActionBoard(t *testing.T, opts Options) *actionBoard {
	t.Helper()
	ctx := t.Context()
	b := &actionBoard{root: t.TempDir(), core: hctest.New(), app: apptest.New()}
	run := func(id string) string {
		term, err := b.core.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "rotor", hc.LabelRole: "worker", hc.LabelTicket: id}})
		if err != nil {
			t.Fatal(err)
		}
		_ = b.core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle})
		return term.Address
	}
	b.w2, b.w4 = run("00001/02"), run("00001/04")
	write := func(name, status, extra, tail string) {
		testutil.WriteFile(t, b.root, ".scratch/rotor-00001/issues/"+name+".md",
			"---\ntitle: "+strings.ReplaceAll(name[3:], "-", " ")+"\nstatus: "+status+"\n"+extra+"---\n\n# "+name+"\n\nBody.\n"+tail)
	}
	write("01-draft-one", "draft", "", "")
	write("02-working", "in-progress", "worker: "+b.w2+"\n", "")
	write("04-asking", "needs-input", "worker: "+b.w4+"\n", "\n## Question\n\nWhich lock should the board take?\nflock or a pid file?\n")
	write("05-broken", "failed", "attempts: 3\n", "")
	write("06-in-review", "review", "", "")

	opts.Project, opts.Root, opts.MaxAttempts, opts.API = "rotor", b.root, 3, b.core
	if opts.App == nil {
		opts.App = b.app
	}
	opts.Now = func() time.Time { return now }
	b.Model = New(opts)
	stream := b.core.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	drain(t, b.Model, stream)
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 36})
	b.reload(t)
	return b
}

// reload feeds the board its files, as the watcher would after a change.
func (b *actionBoard) reload(t *testing.T) {
	t.Helper()
	f, err := LoadFiles(b.root)
	if err != nil {
		t.Fatal(err)
	}
	send(t, b.Model, FilesMsg{Files: f})
}

func (b *actionBoard) pick(t *testing.T, n int) {
	t.Helper()
	b.sel = ticket.ID{Feature: 1, Number: n}
	if b.selected() == nil {
		t.Fatalf("can't select 00001/%02d", n)
	}
}

// keys presses each key in turn, running what they start.
func (b *actionBoard) keys(t *testing.T, keys ...string) {
	t.Helper()
	for _, k := range keys {
		send(t, b.Model, key(k))
	}
}

func (b *actionBoard) typeText(t *testing.T, s string) {
	t.Helper()
	for _, r := range s {
		if r == '\n' {
			send(t, b.Model, key("enter"))
			continue
		}
		send(t, b.Model, key(string(r)))
	}
}

func (b *actionBoard) status(t *testing.T, n int) ticket.Status {
	t.Helper()
	tk, err := ticket.Find(b.root, ticket.ID{Feature: 1, Number: n})
	if err != nil {
		t.Fatal(err)
	}
	return tk.Status
}

func (b *actionBoard) screen() string { return ansi.Strip(b.Render()) }

func (b *actionBoard) wantNotice(t *testing.T, want string, isErr bool) {
	t.Helper()
	if !strings.Contains(b.notice, want) || b.noticeErr != isErr {
		t.Errorf("notice = %q (error %v), want %q (error %v)", b.notice, b.noticeErr, want, isErr)
	}
}

// pickFeature selects feature serial's card.
func (b *actionBoard) pickFeature(t *testing.T, serial int) {
	t.Helper()
	b.sel = ticket.FeatureID(serial)
	if f := b.selectedFeature(); f == nil || f.Serial != serial {
		t.Fatalf("can't select feature %05d", serial)
	}
}

func TestActionReadyFeature(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.keys(t, "b")
	b.pickFeature(t, 1)
	if b.selected() != nil {
		t.Error("a feature card selects a ticket")
	}
	if hints := b.actionHints(); !slices.Equal(hints, []string{"r ready", "l log"}) {
		t.Errorf("hints %v", hints)
	}
	if !strings.Contains(b.screen(), "▌00001 rotor") {
		t.Errorf("card not selected:\n%s", b.screen())
	}
	b.keys(t, "x")
	b.wantNotice(t, "fail feature 00001: cannot move from draft to failed", true)

	b.keys(t, "r")
	b.wantNotice(t, "00001: draft → ready (1 draft ticket readied)", false)
	for n, want := range map[int]ticket.Status{1: ticket.Ready, 2: ticket.InProgress, 4: ticket.NeedsInput, 5: ticket.Failed, 6: ticket.Review} {
		if s := b.status(t, n); s != want {
			t.Errorf("00001/%02d is %s, want %s", n, s, want)
		}
	}
	b.reload(t)
	b.pickFeature(t, 1)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"l log", "x fail"}) {
		t.Errorf("ready feature hints %v", hints)
	}
	b.keys(t, "r")
	b.wantNotice(t, "ready: feature 00001 is ready: only a draft or failed feature can be readied", true)

	// The inbox is never readied.
	testutil.WriteFile(t, b.root, ".scratch/rotor-00001/spec.md", "---\nstatus: draft\nkind: inbox\n---\n# Inbox\n")
	b.reload(t)
	b.pickFeature(t, 1)
	if hints := b.actionHints(); slices.Contains(hints, "r ready") {
		t.Errorf("inbox hints %v", hints)
	}
	b.keys(t, "r")
	b.wantNotice(t, "ready: feature 00001 is the concern inbox: it is never readied", true)
}

func TestActionReadyFeatureReadOnly(t *testing.T) {
	b := newActionBoard(t, Options{ReadOnly: true})
	b.keys(t, "b")
	b.pickFeature(t, 1)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"l log"}) {
		t.Errorf("read-only hints %v", hints)
	}
	b.keys(t, "r")
	b.wantNotice(t, "r: read-only board", true)
	if s := b.status(t, 1); s != ticket.Draft {
		t.Errorf("00001/01 is %s on a read-only board", s)
	}
}

func TestActionAnswer(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.pick(t, 4)
	b.keys(t, "a")
	if b.mode != modeAnswer {
		t.Fatal("a: no answer form")
	}
	b.typeText(t, "Use flock.\nTake it before reading.")
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "answer", out)

	// q types into the form, it doesn't quit.
	b.typeText(t, " q")
	b.keys(t, "ctrl+s")
	if b.mode != modeBoard {
		t.Fatal("form still open after send")
	}
	b.wantNotice(t, "00001/04: needs-input → in-progress · answer relayed to worker "+b.w4, false)
	sent := b.core.Sent(b.w4)
	if len(sent) != 1 || !strings.Contains(sent[0], "Use flock.\nTake it before reading. q") {
		t.Errorf("sent %q", sent)
	}
	if s := b.status(t, 4); s != ticket.InProgress {
		t.Errorf("status %s", s)
	}
}

func TestActionAnswerBusyWorker(t *testing.T) {
	b := newActionBoard(t, Options{})
	_ = b.core.SetStatus(b.w4, &hc.Status{State: hc.StatusWorking})
	b.pick(t, 4)
	b.keys(t, "a")
	b.typeText(t, "Use flock.")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "answer saved for the worker (worker "+b.w4+" is busy)", false)
	if len(b.core.Sent(b.w4)) != 0 {
		t.Error("sent to a busy worker")
	}
	if waiting, _ := ticket.PendingAnswer(b.root, ticket.ID{Feature: 1, Number: 4}); waiting != "Use flock." {
		t.Errorf("waiting %q", waiting)
	}
}

func TestActionAnswerValidation(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.pick(t, 4)
	b.keys(t, "a")
	b.typeText(t, "  \n ")
	b.keys(t, "ctrl+s")
	if b.mode != modeAnswer || !strings.Contains(b.screen(), "empty answer: type one, or esc to cancel") {
		t.Fatalf("empty answer not refused in the form:\n%s", b.screen())
	}
	b.keys(t, "esc")
	if b.mode != modeBoard {
		t.Fatal("esc: form still open")
	}
	b.wantNotice(t, "answer cancelled", false)
	if s := b.status(t, 4); s != ticket.NeedsInput || len(b.core.Sent(b.w4)) != 0 {
		t.Errorf("a cancelled answer changed something: %s, sent %q", s, b.core.Sent(b.w4))
	}

	// Only a ticket with a question takes an answer.
	b.pick(t, 2)
	b.keys(t, "a")
	if b.mode != modeBoard {
		t.Error("answer form for an in-progress ticket")
	}
	b.wantNotice(t, "answer: 00001/02 is in-progress, not needs-input", true)
}

func TestActionConfirm(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.pick(t, 2)
	b.keys(t, "x")
	if b.mode != modeConfirm {
		t.Fatal("x: no confirmation")
	}
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "confirm", out)
	b.keys(t, "n")
	b.wantNotice(t, "cancelled", false)
	if s := b.status(t, 2); s != ticket.InProgress {
		t.Fatalf("cancelled fail moved the ticket to %s", s)
	}

	b.keys(t, "x", "y")
	b.wantNotice(t, "00001/02: in-progress → failed", false)
	if s := b.status(t, 2); s != ticket.Failed {
		t.Fatalf("status %s", s)
	}
	evs, _ := events.Read(b.root)
	if last := evs[len(evs)-1]; last.Actor != "human" || last.Detail != FailReason {
		t.Errorf("event %+v", last)
	}

	b.reload(t)
	b.pick(t, 2)
	b.keys(t, "x")
	if b.mode != modeBoard {
		t.Error("confirmation to fail a failed ticket")
	}
	b.wantNotice(t, "cannot move from failed to failed", true)

	b.keys(t, "R")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "retry 00001/02 (back to ready, attempts reset)?") {
		t.Fatalf("R: no confirmation:\n%s", b.screen())
	}
	b.keys(t, "y")
	b.wantNotice(t, "00001/02: failed → ready", false)
	if s := b.status(t, 2); s != ticket.Ready {
		t.Errorf("status %s", s)
	}

	b.pick(t, 6)
	b.keys(t, "R")
	b.wantNotice(t, "retry: 00001/06 is review, not failed", true)
}

func TestActionReadOnly(t *testing.T) {
	b := newActionBoard(t, Options{ReadOnly: true})
	b.keys(t, "b")
	for _, tc := range []struct {
		n   int
		key string
	}{{4, "a"}, {2, "x"}, {5, "R"}, {6, "m"}} {
		b.pick(t, tc.n)
		b.keys(t, tc.key)
		if b.mode != modeBoard {
			t.Errorf("%s opened a form on a read-only board", tc.key)
			b.keys(t, "esc")
		}
		b.wantNotice(t, tc.key+": read-only board", true)
	}
	for n, want := range map[int]ticket.Status{1: ticket.Draft, 2: ticket.InProgress, 4: ticket.NeedsInput, 5: ticket.Failed} {
		if s := b.status(t, n); s != want {
			t.Errorf("00001/%02d is %s on a read-only board", n, s)
		}
	}
	// Looking is fine.
	b.pick(t, 2)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"f focus", "l log"}) {
		t.Errorf("read-only hints %v", hints)
	}
	b.keys(t, "f")
	if got := b.app.Focused(); !slices.Equal(got, []string{b.w2}) {
		t.Errorf("focused %v", got)
	}
}

func TestActionFocus(t *testing.T) {
	var attached []string
	b := newActionBoard(t, Options{Attach: func(addr string) tea.Cmd {
		attached = append(attached, addr)
		return nil
	}})
	b.pick(t, 4)
	b.keys(t, "f")
	if got := b.app.Focused(); !slices.Equal(got, []string{b.w4}) || len(attached) != 0 {
		t.Errorf("focused %v, attached %v", got, attached)
	}
	b.wantNotice(t, "focused worker "+b.w4, false)

	// No window: suspend and attach instead.
	b.app.SetUnavailable(true)
	b.keys(t, "f")
	if !slices.Equal(attached, []string{b.w4}) {
		t.Errorf("attached %v", attached)
	}

	// Never attach without a core: hc would start one.
	send(t, b.Model, CoreMsg{Event: hc.Event{Kind: hc.EventDisconnected}})
	b.keys(t, "f")
	if len(attached) != 1 {
		t.Errorf("attached with the core down: %v", attached)
	}
	b.wantNotice(t, "no core to attach to", true)

	b.pick(t, 5)
	b.keys(t, "f")
	b.wantNotice(t, "focus: 00001/05 has no worker", true)
}

func TestActionLogAndMerge(t *testing.T) {
	b := newActionBoard(t, Options{})
	for i, e := range []events.Event{
		{Ticket: "00001/02", From: "ready", To: "in-progress", Actor: "rotor", Detail: "worker " + b.w2},
		{Ticket: "00001/04", From: "ready", To: "in-progress", Actor: "rotor"},
		{Ticket: "00001/02", From: "in-progress", To: "grading", Actor: "worker"},
		{Ticket: "00001/02", From: "grading", To: "in-progress", Actor: "rotor", Detail: "needs_revision: add tests\nand docs"},
	} {
		e.TS = now.Add(time.Duration(i-10) * time.Minute)
		if err := events.Append(b.root, e); err != nil {
			t.Fatal(err)
		}
	}
	b.reload(t)
	b.pick(t, 2)
	b.keys(t, "l")
	if b.mode != modeLog {
		t.Fatal("l: no log")
	}
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "log", out)
	b.keys(t, "esc")
	if b.mode != modeBoard {
		t.Error("esc: log still open")
	}

	b.pick(t, 6)
	if !slices.Contains(b.actionHints(), "m merge") {
		t.Errorf("hints %v", b.actionHints())
	}
	b.pick(t, 2)
	b.keys(t, "m")
	b.wantNotice(t, "merge: 00001/02 is in-progress, not review", true)
}

func TestActionModalQuit(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.pick(t, 4)
	b.keys(t, "a")
	_, cmd := b.Update(key("ctrl+c"))
	if cmd == nil {
		t.Fatal("ctrl+c in the form: no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("ctrl+c in the form: want tea.Quit")
	}
}

func TestActionAnswerFeature(t *testing.T) {
	b := newActionBoard(t, Options{})
	testutil.WriteFile(t, b.root, ".scratch/rotor-00001/spec.md",
		"---\nstatus: in-progress\nworker: "+b.w2+"\n---\n# The feature\n")
	if _, err := feature.Ask(b.root, 1, 1, "Which lock?"); err != nil {
		t.Fatal(err)
	}
	b.reload(t)
	b.keys(t, "b")
	b.pickFeature(t, 1)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"a answer", "f focus", "l log", "x fail"}) {
		t.Errorf("hints %v", hints)
	}
	b.keys(t, "a")
	if b.mode != modeAnswer {
		t.Fatal("a: no answer form")
	}
	if s := b.screen(); !strings.Contains(s, "answer 00001 The feature · asked on 00001/01") || !strings.Contains(s, "Which lock?") {
		t.Errorf("form lacks the question:\n%s", s)
	}
	b.typeText(t, "Use flock.")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "00001: needs-input → in-progress · answer relayed to worker "+b.w2, false)
	if sent := b.core.Sent(b.w2); len(sent) != 1 || !strings.Contains(sent[0], "Use flock.") {
		t.Errorf("sent %q", sent)
	}
	f, err := feature.Find(b.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.InProgress || !strings.HasSuffix(string(f.Ticket(1).Body), "## Answer\n\nUse flock.\n") {
		t.Errorf("feature %s, ticket 01:\n%s", f.Status, f.Ticket(1).Body)
	}

	// Only a feature with a question takes an answer.
	b.reload(t)
	b.pickFeature(t, 1)
	b.keys(t, "a")
	if b.mode != modeBoard {
		t.Error("answer form for an in-progress feature")
	}
	b.wantNotice(t, "answer: feature 00001 is in-progress, not needs-input", true)
}

// featureBoard is an action board whose feature 00001 has a spec in status and a worker labelled
// with the feature in the fake core.
func featureBoard(t *testing.T, opts Options, status string) (*actionBoard, string) {
	t.Helper()
	b := newActionBoard(t, opts)
	term, err := b.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "rotor", hc.LabelRole: hc.RoleWorker, hc.LabelFeature: "00001"}})
	if err != nil {
		t.Fatal(err)
	}
	stream := b.core.Subscribe(t.Context(), hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	drain(t, b.Model, stream)
	testutil.WriteFile(t, b.root, ".scratch/rotor-00001/spec.md",
		"---\nstatus: "+status+"\nattempts: 2\nworker: "+term.Address+"\n---\n# The feature\n")
	b.reload(t)
	b.keys(t, "b", "d")
	b.pickFeature(t, 1)
	return b, term.Address
}

func (b *actionBoard) feature(t *testing.T) *feature.Feature {
	t.Helper()
	f, err := feature.Find(b.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestActionFeatureFocusAndLog(t *testing.T) {
	var attached []string
	b, w := featureBoard(t, Options{Attach: func(addr string) tea.Cmd {
		attached = append(attached, addr)
		return nil
	}}, "in-progress")
	if hints := b.actionHints(); !slices.Equal(hints, []string{"f focus", "l log", "x fail"}) {
		t.Errorf("hints %v", hints)
	}
	// f focuses the feature's worker, as action.Focus does for `rotor ticket focus`.
	b.keys(t, "f")
	if got := b.app.Focused(); !slices.Equal(got, []string{w}) {
		t.Errorf("focused %v, want the feature's worker %s", got, w)
	}
	b.wantNotice(t, "focused worker "+w, false)
	b.app.SetUnavailable(true)
	b.keys(t, "f")
	if !slices.Equal(attached, []string{w}) {
		t.Errorf("attached %v", attached)
	}

	// l shows the feature's log with its tickets' events: action.Log for the feature.
	for i, e := range []events.Event{
		{Ticket: "00001", From: "ready", To: "in-progress", Actor: "rotor", Detail: "worker " + w},
		{Ticket: "00002", From: "ready", To: "in-progress", Actor: "rotor"},
		{Ticket: "00001/01", From: "ready", To: "done", Actor: "worker"},
	} {
		e.TS = now.Add(time.Duration(i-10) * time.Minute)
		if err := events.Append(b.root, e); err != nil {
			t.Fatal(err)
		}
	}
	b.reload(t)
	b.keys(t, "l")
	if b.mode != modeLog {
		t.Fatal("l: no log")
	}
	s := b.screen()
	if !strings.Contains(s, "log 00001 The feature") || !strings.Contains(s, "worker "+w) || !strings.Contains(s, "ready → done  worker") {
		t.Errorf("log lacks the feature's or its ticket's events:\n%s", s)
	}
	if n := strings.Count(s, "ready → in-progress  rotor"); n != 1 {
		t.Errorf("log shows another feature's event:\n%s", s)
	}
}

func TestActionFeatureFailAndRetry(t *testing.T) {
	b, _ := featureBoard(t, Options{}, "in-progress")
	b.keys(t, "x")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "fail feature 00001 (in-progress)?") {
		t.Fatalf("x: no confirmation:\n%s", b.screen())
	}
	b.keys(t, "n")
	if f := b.feature(t); f.Status != ticket.InProgress {
		t.Fatalf("cancelled fail moved the feature to %s", f.Status)
	}
	// x is action.FailFeature, with the board's reason.
	b.keys(t, "x", "y")
	b.wantNotice(t, "00001: in-progress → failed", false)
	if f := b.feature(t); f.Status != ticket.Failed {
		t.Fatalf("status %s", f.Status)
	}
	evs, _ := events.Read(b.root)
	if last := evs[len(evs)-1]; last.Ticket != "00001" || last.Actor != "human" || last.Detail != FailReason {
		t.Errorf("event %+v", last)
	}

	b.reload(t)
	b.pickFeature(t, 1)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"f focus", "l log", "R retry"}) {
		t.Errorf("failed hints %v", hints)
	}
	b.keys(t, "x")
	b.wantNotice(t, "fail feature 00001: cannot move from failed to failed", true)

	// R is action.RetryFeature: back to ready, attempts reset, draft tickets readied.
	b.keys(t, "R")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "retry feature 00001 (back to ready, attempts reset)?") {
		t.Fatalf("R: no confirmation:\n%s", b.screen())
	}
	b.keys(t, "y")
	b.wantNotice(t, "00001: failed → ready (1 draft ticket readied)", false)
	if f := b.feature(t); f.Status != ticket.Ready || f.Attempts != 0 {
		t.Errorf("feature %s attempts %d", f.Status, f.Attempts)
	}
	b.reload(t)
	b.pickFeature(t, 1)
	b.keys(t, "R")
	b.wantNotice(t, "retry: feature 00001 is ready, not failed", true)
	b.keys(t, "m")
	b.wantNotice(t, "merge: 00001 is ready, not review", true)
}

func TestActionFeatureReadOnly(t *testing.T) {
	for _, status := range []string{"draft", "needs-input", "in-progress", "failed", "review"} {
		b, _ := featureBoard(t, Options{ReadOnly: true}, status)
		for _, k := range []string{"r", "a", "x", "R", "m"} {
			b.keys(t, k)
			if b.mode != modeBoard {
				t.Errorf("%s: %s opened a form on a read-only board", status, k)
				b.keys(t, "esc")
			}
			b.wantNotice(t, k+": read-only board", true)
		}
		if f := b.feature(t); string(f.Status) != status {
			t.Errorf("feature moved to %s on a read-only board", f.Status)
		}
		for _, h := range b.actionHints() {
			if h != "f focus" && h != "l log" {
				t.Errorf("%s: read-only hint %q", status, h)
			}
		}
	}
}
