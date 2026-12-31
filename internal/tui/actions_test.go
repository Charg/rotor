package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// actionBoard is a board on a real main checkout whose job 00001 has no spec yet (it is
// draft) and three tickets: a draft (01), a ready one (02) and a done one (03). A worker terminal,
// w, idles in a fake core for tests that give the job a spec naming it.
type actionBoard struct {
	*Model
	root string
	core *hctest.Fake
	app  *apptest.Fake
	w    string
	// stream is the core's events for the board; drain it after starting a terminal.
	stream hc.Stream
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
		testutil.WriteFile(t, b.root, "jobs/rotor-00001/issues/"+name+".md",
			"---\ntitle: "+strings.ReplaceAll(name[3:], "-", " ")+"\nstatus: "+status+"\n---\n\n# "+name+"\n\nBody.\n")
	}
	write("01-draft-one", "draft")
	write("02-ready-two", "ready")
	write("03-done-three", "done")

	opts.Project, opts.Data, opts.MaxAttempts, opts.API = "rotor", b.root, 3, b.core
	if opts.App == nil {
		opts.App = b.app
	}
	opts.Now = func() time.Time { return now }
	b.Model = New(opts)
	b.stream = b.core.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	drain(t, b.Model, b.stream)
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 36})
	b.reload(t)
	return b
}

// reload feeds the board its files, as the watcher would after a change.
func (b *actionBoard) reload(t *testing.T) {
	t.Helper()
	f, err := board.Load(b.root)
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
	tk, err := ticket.Find(b.root, ticket.ID{Job: 1, Number: n})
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

// pickJob selects job serial's card.
func (b *actionBoard) pickJob(t *testing.T, serial int) {
	t.Helper()
	b.sel = ticket.JobID(serial)
	if f := b.selectedJob(); f == nil || f.Serial != serial {
		t.Fatalf("can't select job %05d", serial)
	}
}

func TestActionReadyJob(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.keys(t, "b")
	b.pickJob(t, 1)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"r ready", "B brainstorm", "l log"}) {
		t.Errorf("hints %v", hints)
	}
	if card := b.jobCard(b.files.Jobs[1], 40); b.sel != ticket.JobID(1) || !strings.HasPrefix(card[0], onSurface(" ")[:8]) {
		t.Errorf("card not selected:\n%s", b.screen())
	}
	b.keys(t, "x")
	b.wantNotice(t, "fail job 00001: cannot move from draft to failed", true)

	b.keys(t, "r")
	b.wantNotice(t, "00001: draft → ready (1 draft ticket readied)", false)
	for n, want := range map[int]ticket.Status{1: ticket.Ready, 2: ticket.Ready, 3: ticket.Done} {
		if s := b.status(t, n); s != want {
			t.Errorf("00001/%02d is %s, want %s", n, s, want)
		}
	}
	b.reload(t)
	b.pickJob(t, 1)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"P park", "l log", "x fail"}) {
		t.Errorf("ready feature hints %v", hints)
	}
	b.keys(t, "r")
	b.wantNotice(t, "ready: job 00001 is ready: only a draft or failed job can be readied", true)

	// The inbox is never readied.
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md", "---\nstatus: draft\nkind: inbox\n---\n# Inbox\n")
	b.reload(t)
	b.pickJob(t, 1)
	if hints := b.actionHints(); slices.Contains(hints, "r ready") {
		t.Errorf("inbox hints %v", hints)
	}
	b.keys(t, "r")
	b.wantNotice(t, "ready: job 00001 is the concern inbox: it is never readied", true)
}

func TestActionReadyJobReadOnly(t *testing.T) {
	b := newActionBoard(t, Options{ReadOnly: true})
	b.keys(t, "b")
	b.pickJob(t, 1)
	// The hints are the same as on a writable board; using one is refused.
	if hints := b.actionHints(); !slices.Equal(hints, []string{"r ready", "B brainstorm", "l log"}) {
		t.Errorf("read-only hints %v", hints)
	}
	b.keys(t, "r")
	b.wantNotice(t, "r: read-only board", true)
	// B opens a session and changes no job: a read-only board allows it.
	b.keys(t, "B")
	if strings.Contains(b.notice, "read-only") {
		t.Errorf("B refused on a read-only board: %s", b.notice)
	}
	if s := b.status(t, 1); s != ticket.Draft {
		t.Errorf("00001/01 is %s on a read-only board", s)
	}
}

// askBoard is an action board whose job 00001 is in progress with worker w and has asked a
// question on ticket 01, so it is needs-input.
func askBoard(t *testing.T) *actionBoard {
	t.Helper()
	b := newActionBoard(t, Options{})
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md",
		"---\nstatus: in-progress\nworker: "+b.w+"\n---\n# The feature\n")
	if _, err := job.Ask(b.root, 1, 1, "Which lock should the board take?\nflock or a pid file?"); err != nil {
		t.Fatal(err)
	}
	b.reload(t)
	b.keys(t, "b")
	b.pickJob(t, 1)
	return b
}

func TestActionAnswerJob(t *testing.T) {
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
	f := b.job(t)
	if f.Status != ticket.InProgress || !strings.HasSuffix(string(f.Ticket(1).Body), "## Answer\n\nUse flock.\nTake it before reading. q\n") {
		t.Errorf("job %s, ticket 01:\n%s", f.Status, f.Ticket(1).Body)
	}

	// Only a job with a question takes an answer.
	b.reload(t)
	b.pickJob(t, 1)
	b.keys(t, "a")
	if b.mode != modeBoard {
		t.Error("answer form for an in-progress feature")
	}
	b.wantNotice(t, "answer: job 00001 is in-progress, not needs-input", true)
}

func TestActionAnswerJobBusyWorker(t *testing.T) {
	b := askBoard(t)
	_ = b.core.SetStatus(b.w, &hc.Status{State: hc.StatusWorking})
	b.keys(t, "a")
	b.typeText(t, "Use flock.")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "answer queued in worker "+b.w+"'s inbox: it is working", false)
	if len(b.core.Sent(b.w)) != 0 {
		t.Error("typed into a busy worker")
	}
	if waiting, _ := ticket.PendingAnswer(b.root, ticket.JobID(1)); waiting != "" {
		t.Errorf("waiting %q", waiting)
	}
	if queued, _ := inbox.Pending(inbox.Dir(b.root, 1)); len(queued) != 1 {
		t.Errorf("queued %v", queued)
	}
}

// T on an in-progress job opens the tell form; its message is typed into an idle worker and queued
// in the inbox of a working one, as rotor job tell does.
func TestActionTellJob(t *testing.T) {
	b := newActionBoard(t, Options{})
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md", "---\nstatus: in-progress\nworker: "+b.w+"\n---\n# The feature\n")
	b.reload(t)
	b.keys(t, "b")
	b.pickJob(t, 1)
	if hints := b.actionHints(); !slices.Contains(hints, "T tell") {
		t.Errorf("hints %v", hints)
	}
	b.keys(t, "T")
	if b.mode != modeTell || !strings.Contains(b.screen(), "tell the worker of 00001 The feature") {
		t.Fatalf("T: mode %v\n%s", b.mode, b.screen())
	}
	b.keys(t, "ctrl+s")
	if b.mode != modeTell || !strings.Contains(b.screen(), "empty message") {
		t.Fatalf("empty message not refused:\n%s", b.screen())
	}
	b.typeText(t, "Rebase first.")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "00001: typed into worker "+b.w, false)
	want := action.TellMessage(1, action.TellFromPerson, "Rebase first.")
	if sent := b.core.Sent(b.w); len(sent) != 1 || sent[0] != want {
		t.Errorf("sent %q", sent)
	}

	_ = b.core.SetStatus(b.w, &hc.Status{State: hc.StatusWorking})
	b.keys(t, "T")
	b.typeText(t, "And run the tests.")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "00001: queued in worker "+b.w+"'s inbox: it is working", false)
	if queued, _ := inbox.Pending(inbox.Dir(b.root, 1)); len(queued) != 1 || len(b.core.Sent(b.w)) != 1 {
		t.Errorf("queued %v, sent %q", queued, b.core.Sent(b.w))
	}

	// A done job has no worker to tell.
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md", "---\nstatus: done\n---\n# The feature\n")
	b.reload(t)
	b.keys(t, "d")
	b.pickJob(t, 1)
	b.keys(t, "T")
	if b.mode != modeBoard {
		t.Error("tell form for a done job")
	}
	b.wantNotice(t, "tell: job 00001 is done: it has no worker to tell", true)
}

func TestActionAnswerJobValidation(t *testing.T) {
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
	if f := b.job(t); f.Status != ticket.NeedsInput || len(b.core.Sent(b.w)) != 0 {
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

// jobBoard is an action board whose job 00001 has a spec in status and a worker labelled
// with the job in the fake core.
func jobBoard(t *testing.T, opts Options, status string) (*actionBoard, string) {
	t.Helper()
	b := newActionBoard(t, opts)
	term, err := b.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "rotor", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001"}})
	if err != nil {
		t.Fatal(err)
	}
	stream := b.core.Subscribe(t.Context(), hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	drain(t, b.Model, stream)
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md",
		"---\nstatus: "+status+"\nattempts: 2\nworker: "+term.Address+"\n---\n# The feature\n")
	b.reload(t)
	b.keys(t, "b", "d")
	b.pickJob(t, 1)
	return b, term.Address
}

func (b *actionBoard) job(t *testing.T) *job.Job {
	t.Helper()
	f, err := job.Find(b.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestActionJobFocusAndLog(t *testing.T) {
	var attached []string
	b, w := jobBoard(t, Options{Attach: func(addr string) tea.Cmd {
		attached = append(attached, addr)
		return nil
	}}, "in-progress")
	if hints := b.actionHints(); !slices.Equal(hints, []string{"T tell", "f focus", "l log", "x fail"}) {
		t.Errorf("hints %v", hints)
	}
	// f focuses the job's worker, as action.Focus does for `rotor job focus`.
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

	// l shows the job's log with its tickets' events: action.Log for the job.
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

// B opens a draft's shaping session through action.ShapeJob, focuses it while it runs, and
// refuses a job that isn't a draft.
func TestActionJobShape(t *testing.T) {
	var attached []string
	b := newActionBoard(t, Options{Config: config.Default("/src/rotor"), Attach: func(addr string) tea.Cmd {
		attached = append(attached, addr)
		return nil
	}})
	b.app.SetUnavailable(true) // headless: B attaches, as f does
	b.pickJob(t, 1)
	if hints := b.actionHints(); !slices.Contains(hints, "B brainstorm") {
		t.Errorf("draft hints %v lack B brainstorm", hints)
	}
	b.keys(t, "B")
	runs := b.core.CallsTo("terminal.run")
	p := runs[len(runs)-1].(hc.RunParams)
	if p.Labels[hc.LabelRole] != hc.RoleShaper || p.Labels[hc.LabelJob] != "00001" || p.Labels[hc.LabelProject] != "rotor" || p.Cwd != "/src/rotor" {
		t.Fatalf("B ran %+v; want job 00001's shaping session", p)
	}
	shaper, err := b.core.Get(t.Context(), p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(attached, []string{shaper.Address}) {
		t.Errorf("attached %v, want %s", attached, shaper.Address)
	}
	// The shaping session is no worker, and the expanded pane names it.
	drain(t, b.Model, b.stream)
	if _, ok := b.state().Worker(b.job(t)); ok {
		t.Error("the shaping session counts as the job's worker")
	}
	b.showDetail, b.expanded = true, true
	if s := b.screen(); !strings.Contains(s, "Shaping  "+shaper.Address) {
		t.Errorf("expanded pane doesn't name the shaping session:\n%s", s)
	}

	// Again while it runs: no second session.
	n := len(b.core.CallsTo("terminal.run"))
	if len(b.shaping) != 0 {
		t.Errorf("B still marked as opening %v after its result", b.shaping)
	}
	b.keys(t, "B")
	if got := len(b.core.CallsTo("terminal.run")); got != n {
		t.Errorf("second B started %d terminals", got-n)
	}
	if !slices.Equal(attached, []string{shaper.Address, shaper.Address}) {
		t.Errorf("attached %v", attached)
	}

	// A B already opening the session refuses another.
	b.shaping = map[int]bool{1: true}
	b.keys(t, "B")
	b.wantNotice(t, "already opening", true)
	if got := len(b.core.CallsTo("terminal.run")); got != n {
		t.Errorf("B while one is opening started %d terminals", got-n)
	}
	b.shaping = nil

	// A finished shaping session is no longer named.
	if err := b.core.Finish(shaper.Address, 0); err != nil {
		t.Fatal(err)
	}
	drain(t, b.Model, b.stream)
	if s := b.screen(); strings.Contains(s, "Shaping  ") {
		t.Errorf("expanded pane names a finished shaping session:\n%s", s)
	}

	// The concern inbox, though a draft, is never shaped.
	testutil.WriteFile(t, b.root, "jobs/inbox-00002/spec.md", "---\nstatus: draft\nkind: inbox\n---\n# Concerns\n")
	b.reload(t)
	inbox := b.files.Jobs[2]
	if inbox == nil {
		t.Fatal("no inbox job")
	}
	b.sel = ticket.JobID(2)
	if f := b.selectedJob(); f != nil {
		if hints := b.actionHints(); slices.Contains(hints, "B brainstorm") {
			t.Errorf("inbox hints %v offer B", hints)
		}
		b.keys(t, "B")
		b.wantNotice(t, "concern inbox", true)
	}
	if cmd := b.shape(inbox); cmd != nil {
		t.Error("B on the inbox started its action")
	}
	b.wantNotice(t, "concern inbox", true)
	if got := len(b.core.CallsTo("terminal.run")); got != n {
		t.Errorf("B on the inbox started %d terminals", got-n)
	}
	b.pickJob(t, 1)

	// Not a draft: an error, nothing started, no hint.
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md", "---\nstatus: ready\n---\n# The feature\n")
	b.reload(t)
	b.keys(t, "B")
	b.wantNotice(t, "brainstorm: job 00001 is ready", true)
	if got := len(b.core.CallsTo("terminal.run")); got != n {
		t.Errorf("B on a ready job started %d terminals", got-n)
	}
	if hints := b.actionHints(); slices.Contains(hints, "B brainstorm") {
		t.Errorf("ready hints %v offer B", hints)
	}
}

func TestActionJobFocusNoWorker(t *testing.T) {
	b := newActionBoard(t, Options{})
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md", "---\nstatus: failed\n---\n# The feature\n")
	b.reload(t)
	b.pickJob(t, 1)
	b.keys(t, "f")
	b.wantNotice(t, "focus: 00001 has no worker", true)
}

func TestActionJobFailAndRetry(t *testing.T) {
	b, _ := jobBoard(t, Options{}, "in-progress")
	b.keys(t, "x")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "fail job 00001 (in-progress)?") {
		t.Fatalf("x: no confirmation:\n%s", b.screen())
	}
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "confirm", out)
	b.keys(t, "n")
	b.wantNotice(t, "cancelled", false)
	if f := b.job(t); f.Status != ticket.InProgress {
		t.Fatalf("cancelled fail moved the feature to %s", f.Status)
	}
	// x is action.FailJob, with the board's reason.
	b.keys(t, "x", "y")
	b.wantNotice(t, "00001: in-progress → failed", false)
	if f := b.job(t); f.Status != ticket.Failed {
		t.Fatalf("status %s", f.Status)
	}
	evs, _ := events.Read(b.root)
	if last := evs[len(evs)-1]; last.Ticket != "00001" || last.Actor != "human" || last.Detail != FailReason {
		t.Errorf("event %+v", last)
	}

	b.reload(t)
	b.pickJob(t, 1)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"P park", "f focus", "l log", "R retry"}) {
		t.Errorf("failed hints %v", hints)
	}
	b.keys(t, "x")
	if b.mode != modeBoard {
		t.Error("confirmation to fail a failed feature")
	}
	b.wantNotice(t, "fail job 00001: cannot move from failed to failed", true)

	// R is action.RetryJob: back to ready, attempts reset, draft tickets readied.
	b.keys(t, "R")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "retry job 00001 (back to ready, attempts reset)?") {
		t.Fatalf("R: no confirmation:\n%s", b.screen())
	}
	b.keys(t, "y")
	b.wantNotice(t, "00001: failed → ready (1 draft ticket readied)", false)
	if f := b.job(t); f.Status != ticket.Ready || f.Attempts != 0 {
		t.Errorf("job %s attempts %d", f.Status, f.Attempts)
	}
	b.reload(t)
	b.pickJob(t, 1)
	b.keys(t, "R")
	b.wantNotice(t, "retry: job 00001 is ready, not failed", true)
	b.keys(t, "m")
	b.wantNotice(t, "merge: 00001 is ready, not merging", true)
}

// P parks a ready job back to draft with its ready tickets, after a confirmation.
func TestActionJobPark(t *testing.T) {
	b, _ := jobBoard(t, Options{}, "ready")
	if hints := b.actionHints(); !slices.Contains(hints, "P park") {
		t.Errorf("ready hints %v", hints)
	}
	b.keys(t, "P")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "park job 00001 (back to draft)?") {
		t.Fatalf("P: no confirmation:\n%s", b.screen())
	}
	b.keys(t, "n")
	if f := b.job(t); f.Status != ticket.Ready || b.status(t, 2) != ticket.Ready {
		t.Fatalf("declined park moved the job to %s", f.Status)
	}
	b.keys(t, "P", "y")
	b.wantNotice(t, "00001: ready → draft (1 ready ticket parked)", false)
	if f := b.job(t); f.Status != ticket.Draft {
		t.Errorf("job is %s, want draft", f.Status)
	}
	for n, want := range map[int]ticket.Status{1: ticket.Draft, 2: ticket.Draft, 3: ticket.Done} {
		if s := b.status(t, n); s != want {
			t.Errorf("00001/%02d is %s, want %s", n, s, want)
		}
	}
	b.reload(t)
	b.pickJob(t, 1)
	if hints := b.actionHints(); slices.Contains(hints, "P park") {
		t.Errorf("draft hints %v", hints)
	}
	b.keys(t, "P")
	if b.mode != modeBoard {
		t.Error("confirmation to park a draft")
	}
	b.wantNotice(t, "park: job 00001 is draft: only a ready or failed job can be parked", true)

	b, _ = jobBoard(t, Options{}, "in-progress")
	if hints := b.actionHints(); slices.Contains(hints, "P park") {
		t.Errorf("in-progress hints %v", hints)
	}
}

// P parks a failed job rotor never dispatched too, after a confirmation.
func TestActionJobParkFailed(t *testing.T) {
	b, _ := jobBoard(t, Options{}, "failed")
	if hints := b.actionHints(); !slices.Contains(hints, "P park") {
		t.Errorf("failed hints %v", hints)
	}
	b.keys(t, "P")
	if b.mode != modeConfirm || !strings.Contains(b.screen(), "park job 00001 (back to draft)?") {
		t.Fatalf("P: no confirmation:\n%s", b.screen())
	}
	b.keys(t, "y")
	b.wantNotice(t, "00001: failed → draft (1 ready ticket parked)", false)
	if f := b.job(t); f.Status != ticket.Draft || b.status(t, 2) != ticket.Draft {
		t.Errorf("job is %s, its ready ticket %s, want draft", f.Status, b.status(t, 2))
	}
}

// A failed job dispatched before has no P hint, and P shows ParkJob's refusal.
func TestActionJobParkFailedDispatched(t *testing.T) {
	b, _ := jobBoard(t, Options{}, "failed")
	if err := events.Append(b.root, events.Event{Ticket: "00001", From: "ready", To: "in-progress", Actor: "rotor"}); err != nil {
		t.Fatal(err)
	}
	b.reload(t)
	b.pickJob(t, 1)
	if hints := b.actionHints(); slices.Contains(hints, "P park") {
		t.Errorf("dispatched failed job's hints %v", hints)
	}
	b.keys(t, "P", "y")
	b.wantNotice(t, "rotor job retry 00001", true)
	if f := b.job(t); f.Status != ticket.Failed || b.status(t, 2) != ticket.Ready {
		t.Errorf("refused park moved the job to %s", f.Status)
	}
}

// P on a ready job dispatched before shows ParkJob's refusal and changes nothing.
func TestActionJobParkDispatched(t *testing.T) {
	b, _ := jobBoard(t, Options{}, "ready")
	if err := events.Append(b.root, events.Event{Ticket: "00001", From: "ready", To: "in-progress", Actor: "rotor"}); err != nil {
		t.Fatal(err)
	}
	b.keys(t, "P", "y")
	b.wantNotice(t, "rotor job fail 00001", true)
	if f := b.job(t); f.Status != ticket.Ready || b.status(t, 2) != ticket.Ready {
		t.Errorf("refused park moved the job to %s", f.Status)
	}
}

func TestActionJobReadOnly(t *testing.T) {
	for _, status := range []string{"draft", "ready", "needs-input", "in-progress", "failed", "merging"} {
		b, w := jobBoard(t, Options{ReadOnly: true}, status)
		for _, k := range []string{"r", "P", "a", "x", "R", "m", "D"} {
			b.keys(t, k)
			if b.mode != modeBoard {
				t.Errorf("%s: %s opened a form on a read-only board", status, k)
				b.keys(t, "esc")
			}
			b.wantNotice(t, k+": read-only board", true)
		}
		if f := b.job(t); string(f.Status) != status {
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

// In the job view, r on a draft ticket readies just that ticket; on a read-only board it is
// refused like the board's key.
func TestActionViewReadiesTicket(t *testing.T) {
	b := newActionBoard(t, Options{})
	b.showDrafts, b.showDone = true, true
	b.fixSelection()
	if b.sel != ticket.JobID(1) {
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
