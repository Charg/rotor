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

// actionBoard is a board on a real main checkout whose feature 00001 has no spec yet (it is
// draft) and three tickets: a draft (01), a ready one (02) and a done one (03). A worker terminal,
// w, idles in a fake core for tests that give the feature a spec naming it.
type actionBoard struct {
	*Model
	root string
	core *hctest.Fake
	app  *apptest.Fake
	w    string
}

func newActionBoard(t *testing.T, opts Options) *actionBoard {
	t.Helper()
	ctx := t.Context()
	b := &actionBoard{root: t.TempDir(), core: hctest.New(), app: apptest.New()}
	term, err := b.core.Run(ctx, hc.RunParams{Labels: map[string]string{hc.LabelProject: "rotor", hc.LabelRole: hc.RoleWorker}})
	if err != nil {
		t.Fatal(err)
	}
	_ = b.core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle})
	b.w = term.Address
	write := func(name, status string) {
		testutil.WriteFile(t, b.root, ".scratch/rotor-00001/issues/"+name+".md",
			"---\ntitle: "+strings.ReplaceAll(name[3:], "-", " ")+"\nstatus: "+status+"\n---\n\n# "+name+"\n\nBody.\n")
	}
	write("01-draft-one", "draft")
	write("02-ready-two", "ready")
	write("03-done-three", "done")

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
	for n, want := range map[int]ticket.Status{1: ticket.Ready, 2: ticket.Ready, 3: ticket.Done} {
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
	// The hints are the same as on a writable board; using one is refused.
	if hints := b.actionHints(); !slices.Equal(hints, []string{"r ready", "l log"}) {
		t.Errorf("read-only hints %v", hints)
	}
	b.keys(t, "r")
	b.wantNotice(t, "r: read-only board", true)
	if s := b.status(t, 1); s != ticket.Draft {
		t.Errorf("00001/01 is %s on a read-only board", s)
	}
}

// askBoard is an action board whose feature 00001 is in progress with worker w and has asked a
// question on ticket 01, so it is needs-input.
func askBoard(t *testing.T) *actionBoard {
	t.Helper()
	b := newActionBoard(t, Options{})
	testutil.WriteFile(t, b.root, ".scratch/rotor-00001/spec.md",
		"---\nstatus: in-progress\nworker: "+b.w+"\n---\n# The feature\n")
	if _, err := feature.Ask(b.root, 1, 1, "Which lock should the board take?\nflock or a pid file?"); err != nil {
		t.Fatal(err)
	}
	b.reload(t)
	b.keys(t, "b")
	b.pickFeature(t, 1)
	return b
}

func TestActionAnswerFeature(t *testing.T) {
	b := askBoard(t)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"a answer", "f focus", "l log", "x fail"}) {
		t.Errorf("hints %v", hints)
	}
	b.keys(t, "a")
	if b.mode != modeAnswer {
		t.Fatal("a: no answer form")
	}
	if s := b.screen(); !strings.Contains(s, "answer 00001 The feature · asked on 00001/01") || !strings.Contains(s, "Which lock should the board take?") {
		t.Errorf("form lacks the question:\n%s", s)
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
	b.wantNotice(t, "00001: needs-input → in-progress · answer relayed to worker "+b.w, false)
	if sent := b.core.Sent(b.w); len(sent) != 1 || !strings.Contains(sent[0], "Use flock.\nTake it before reading. q") {
		t.Errorf("sent %q", sent)
	}
	f := b.feature(t)
	if f.Status != ticket.InProgress || !strings.HasSuffix(string(f.Ticket(1).Body), "## Answer\n\nUse flock.\nTake it before reading. q\n") {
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

func TestActionAnswerFeatureBusyWorker(t *testing.T) {
	b := askBoard(t)
	_ = b.core.SetStatus(b.w, &hc.Status{State: hc.StatusWorking})
	b.keys(t, "a")
	b.typeText(t, "Use flock.")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "answer saved for the worker (worker "+b.w+" is busy)", false)
	if len(b.core.Sent(b.w)) != 0 {
		t.Error("sent to a busy worker")
	}
	if waiting, _ := ticket.PendingAnswer(b.root, ticket.FeatureID(1)); waiting != "Use flock." {
		t.Errorf("waiting %q", waiting)
	}
}

func TestActionAnswerFeatureValidation(t *testing.T) {
	b := askBoard(t)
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
	if f := b.feature(t); f.Status != ticket.NeedsInput || len(b.core.Sent(b.w)) != 0 {
		t.Errorf("a cancelled answer changed something: %s, sent %q", f.Status, b.core.Sent(b.w))
	}
}

func TestActionModalQuit(t *testing.T) {
	b := askBoard(t)
	b.keys(t, "a")
	_, cmd := b.Update(key("ctrl+c"))
	if cmd == nil {
		t.Fatal("ctrl+c in the form: no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("ctrl+c in the form: want tea.Quit")
	}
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
	// f focuses the feature's worker, as action.Focus does for `rotor feature focus`.
	b.keys(t, "f")
	if got := b.app.Focused(); !slices.Equal(got, []string{w}) || len(attached) != 0 {
		t.Errorf("focused %v, attached %v, want the feature's worker %s", got, attached, w)
	}
	b.wantNotice(t, "focused worker "+w, false)

	// No window: suspend and attach instead.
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
		{Ticket: "00001", From: "in-progress", To: "grading", Actor: "worker"},
		{Ticket: "00001", From: "grading", To: "in-progress", Actor: "rotor", Detail: "needs_revision: add tests\nand docs"},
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
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "log", out)
	s := b.screen()
	if !strings.Contains(s, "log 00001 The feature") || !strings.Contains(s, "worker "+w) || !strings.Contains(s, "ready → done  worker") {
		t.Errorf("log lacks the feature's or its ticket's events:\n%s", s)
	}
	if n := strings.Count(s, "ready → in-progress  rotor"); n != 1 {
		t.Errorf("log shows another feature's event:\n%s", s)
	}
	b.keys(t, "esc")
	if b.mode != modeBoard {
		t.Error("esc: log still open")
	}

	// Never attach without a core: hc would start one.
	send(t, b.Model, CoreMsg{Event: hc.Event{Kind: hc.EventDisconnected}})
	b.keys(t, "f")
	if len(attached) != 1 {
		t.Errorf("attached with the core down: %v", attached)
	}
	b.wantNotice(t, "no core to attach to", true)
}

func TestActionFeatureFocusNoWorker(t *testing.T) {
	b := newActionBoard(t, Options{})
	testutil.WriteFile(t, b.root, ".scratch/rotor-00001/spec.md", "---\nstatus: failed\n---\n# The feature\n")
	b.reload(t)
	b.pickFeature(t, 1)
	b.keys(t, "f")
	b.wantNotice(t, "focus: 00001 has no worker", true)
}

func TestActionFeatureFailAndRetry(t *testing.T) {
	b, _ := featureBoard(t, Options{}, "in-progress")
	b.keys(t, "x")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "fail feature 00001 (in-progress)?") {
		t.Fatalf("x: no confirmation:\n%s", b.screen())
	}
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "confirm", out)
	b.keys(t, "n")
	b.wantNotice(t, "cancelled", false)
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
	if b.mode != modeBoard {
		t.Error("confirmation to fail a failed feature")
	}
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
		b, w := featureBoard(t, Options{ReadOnly: true}, status)
		for _, k := range []string{"r", "a", "x", "R", "m", "D"} {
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
		// Mutating hints show struck through.
		foot := b.footer(200, 0)
		for _, h := range b.actionHints() {
			if mutates(h[:1]) && !strings.Contains(foot, stStruck.Render(h)) {
				t.Errorf("%s: read-only hint %q not struck through in %q", status, h, foot)
			}
		}
		// Looking is fine.
		b.keys(t, "f")
		if got := b.app.Focused(); !slices.Equal(got, []string{w}) {
			t.Errorf("%s: focused %v on a read-only board", status, got)
		}
	}
}

// In the feature view, r on a draft ticket readies just that ticket; on a read-only board it is
// refused like the board's key.
func TestActionViewReadiesTicket(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.showDrafts, b.showDone = true, true
	b.fixSelection()
	if b.sel != ticket.FeatureID(1) {
		t.Fatalf("selected %s", b.sel)
	}
	b.keys(t, "enter", "j")
	if hints := strings.Join(b.viewHints(), " · "); !strings.Contains(hints, "r ready 01") {
		t.Errorf("hints %q", hints)
	}
	b.keys(t, "r")
	if got := b.status(t, 1); got != ticket.Ready {
		t.Fatalf("ticket 01 is %s, want ready (notice %q)", got, b.notice)
	}
	if got := b.status(t, 2); got != ticket.Ready {
		t.Errorf("ticket 02 is %s", got)
	}

	ro := newActionBoard(t, Options{ReadOnly: true})
	ro.showDrafts = true
	ro.fixSelection()
	ro.keys(t, "enter", "j", "r")
	if !ro.noticeErr || !strings.Contains(ro.notice, "read-only") || ro.status(t, 1) != ticket.Draft {
		t.Errorf("read-only: notice %q, ticket %s", ro.notice, ro.status(t, 1))
	}
}
