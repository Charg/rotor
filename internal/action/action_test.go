package action

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

var (
	asking  = ticket.ID{Feature: 1, Number: 3}
	working = ticket.ID{Feature: 1, Number: 2}
)

// project writes a needs-input ticket 03 and an in-progress ticket 02 whose worker is worker.
func project(t *testing.T, worker string) string {
	t.Helper()
	root := t.TempDir()
	w := ""
	if worker != "" {
		w = "worker: " + worker + "\n"
	}
	testutil.WriteFile(t, root, ".scratch/rotor-00001/issues/03-asking.md",
		"---\ntitle: Asking\nstatus: needs-input\n"+w+"---\n\nBody.\n\n## Question\n\nWhich lock?\n")
	testutil.WriteFile(t, root, ".scratch/rotor-00001/issues/02-working.md",
		"---\ntitle: Working\nstatus: in-progress\n"+w+"---\n\nBody.\n")
	testutil.WriteFile(t, root, ".scratch/rotor-00001/issues/01-draft.md",
		"---\ntitle: Draft\nstatus: draft\n---\n\nBody.\n")
	return root
}

// worker starts a worker terminal in core with status state ("" for none yet).
func worker(t *testing.T, core *hctest.Fake, state string) string {
	t.Helper()
	term, err := core.Run(t.Context(), hc.RunParams{Name: "rotor-00001-03"})
	if err != nil {
		t.Fatal(err)
	}
	if state != "" {
		if err := core.SetStatus(term.Address, &hc.Status{State: state}); err != nil {
			t.Fatal(err)
		}
	}
	return term.Address
}

func find(t *testing.T, root string, id ticket.ID) *ticket.Ticket {
	t.Helper()
	tk, err := ticket.Find(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func pending(t *testing.T, root string, id ticket.ID) string {
	t.Helper()
	s, err := ticket.PendingAnswer(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readEvents(t *testing.T, root string) []events.Event {
	t.Helper()
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestAnswerRelay(t *testing.T) {
	tests := []struct {
		name string
		// setup starts the worker, or not, and returns its address for the ticket.
		setup       func(t *testing.T, core *hctest.Fake) string
		noCore      bool
		wantSent    bool
		wantWaiting string
	}{
		{name: "idle worker gets it", wantSent: true,
			setup: func(t *testing.T, c *hctest.Fake) string { return worker(t, c, hc.StatusIdle) }},
		{name: "done counts as idle", wantSent: true,
			setup: func(t *testing.T, c *hctest.Fake) string { return worker(t, c, hc.StatusDone) }},
		{name: "busy worker (status_mismatch)", wantWaiting: "worker t1 is busy",
			setup: func(t *testing.T, c *hctest.Fake) string { return worker(t, c, hc.StatusWorking) }},
		{name: "blocked worker", wantWaiting: "worker t1 is busy",
			setup: func(t *testing.T, c *hctest.Fake) string {
				addr := worker(t, c, "")
				_ = c.SetStatus(addr, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission})
				return addr
			}},
		{name: "worker finished", wantWaiting: "worker t1 is gone",
			setup: func(t *testing.T, c *hctest.Fake) string {
				addr := worker(t, c, hc.StatusIdle)
				_ = c.Finish(addr, 0)
				return addr
			}},
		{name: "worker removed", wantWaiting: "worker t9 is gone",
			setup: func(*testing.T, *hctest.Fake) string { return "t9" }},
		{name: "no worker recorded", wantWaiting: "the ticket has no worker",
			setup: func(*testing.T, *hctest.Fake) string { return "" }},
		{name: "no core", noCore: true, wantWaiting: "herdr-core is not reachable",
			setup: func(*testing.T, *hctest.Fake) string { return "t1" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			core := hctest.New()
			addr := tt.setup(t, core)
			root := project(t, addr)
			var api hc.API = core
			if tt.noCore {
				api = nil
			}

			res, err := Answer(t.Context(), root, api, ticket.Human, asking, "  Use flock.\nWith a timeout.\n")
			if err != nil {
				t.Fatal(err)
			}
			tk := find(t, root, asking)
			if tk.Status != ticket.InProgress || !strings.Contains(string(tk.Body), "## Answer\n\nUse flock.\nWith a timeout.\n") {
				t.Errorf("ticket %s:\n%s", tk.Status, tk.Body)
			}
			sent := core.Sent(addr)
			if tt.wantSent {
				if !res.Delivered || res.Worker != addr || len(sent) != 1 || !strings.Contains(sent[0], "Use flock.\nWith a timeout.") {
					t.Errorf("result %+v, sent %q", res, sent)
				}
				if p := pending(t, root, asking); p != "" {
					t.Errorf("delivered answer still waiting: %q", p)
				}
			} else {
				if res.Delivered || res.Waiting != tt.wantWaiting || len(sent) != 0 {
					t.Errorf("result %+v, sent %q; want waiting %q", res, sent, tt.wantWaiting)
				}
				if p := pending(t, root, asking); p != "Use flock.\nWith a timeout." {
					t.Errorf("waiting answer = %q", p)
				}
			}
			// Always if idle; only a "done" worker is retried without the condition.
			for i, c := range core.CallsTo("terminal.send") {
				if p := c.(hc.SendParams); p.If != hc.StatusIdle && (tt.name != "done counts as idle" || i == 0) {
					t.Errorf("send %d with if %q", i, p.If)
				}
			}
			evs := readEvents(t, root)
			if len(evs) != 2 || evs[0].To != "in-progress" || evs[0].Actor != "human" || evs[1].Detail != res.String() {
				t.Errorf("events %+v", evs)
			}
		})
	}
}

func TestAnswerRejected(t *testing.T) {
	core := hctest.New()
	addr := worker(t, core, hc.StatusIdle)
	root := project(t, addr)
	for _, tc := range []struct {
		name string
		id   ticket.ID
		text string
		want string
	}{
		{"empty", asking, " \n\t ", "empty answer"},
		{"not asking", working, "yes", "ticket 00001/02 is in-progress, not needs-input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Answer(t.Context(), root, core, ticket.Human, tc.id, tc.text); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := Answer(t.Context(), root, core, ticket.Worker, asking, "yes"); err == nil {
		t.Error("a worker answered its own question")
	}
	if len(core.Sent(addr)) != 0 || len(readEvents(t, root)) != 0 || find(t, root, asking).Status != ticket.NeedsInput {
		t.Error("a rejected answer changed something")
	}
}

func TestDeliverAnswers(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusWorking)
	root := project(t, addr)
	if _, err := Answer(ctx, root, core, ticket.Human, asking, "First."); err != nil {
		t.Fatal(err)
	}

	// Still busy: nothing happens and the answer keeps waiting.
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("busy: %+v", got)
	}
	if pending(t, root, asking) != "First." {
		t.Fatal("answer no longer waiting")
	}

	// Gone, then back under a new worker that is idle: it gets the answer.
	_ = core.Finish(addr, 0)
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("gone: %+v", got)
	}
	fresh := worker(t, core, hc.StatusIdle)
	if _, _, err := ticket.Update(root, asking, ticket.InProgress, ticket.Rotor, "redispatch", func(tk *ticket.Ticket) error {
		tk.SetWorker(fresh)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := DeliverAnswers(ctx, root, core)
	if len(got) != 1 || got[0].ID != asking || got[0].Err != nil || got[0].Detail != "answer relayed to worker "+fresh {
		t.Fatalf("idle: %+v", got)
	}
	if sent := core.Sent(fresh); len(sent) != 1 || !strings.Contains(sent[0], "First.") {
		t.Errorf("sent %q", sent)
	}
	if pending(t, root, asking) != "" {
		t.Error("delivered answer still waiting")
	}
	evs := readEvents(t, root)
	if last := evs[len(evs)-1]; last.Actor != "rotor" || last.Detail != "answer relayed to worker "+fresh {
		t.Errorf("last event %+v", last)
	}
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("second pass: %+v", got)
	}
}

func TestDeliverAnswersDropsStale(t *testing.T) {
	core := hctest.New()
	addr := worker(t, core, hc.StatusIdle)
	root := project(t, addr)
	unlock, _ := ticket.Lock(root)
	_ = ticket.SaveAnswer(root, ticket.ID{Feature: 1, Number: 1}, "Too late.")
	unlock()
	got := DeliverAnswers(t.Context(), root, core)
	if len(got) != 1 || got[0].Detail != "waiting answer dropped: the ticket is draft" || got[0].Err != nil {
		t.Fatalf("%+v", got)
	}
	if len(core.Sent(addr)) != 0 {
		t.Error("sent to a ticket that moved on")
	}
	if ids, _ := ticket.PendingAnswers(root); len(ids) != 0 {
		t.Errorf("still waiting: %v", ids)
	}
}

func TestAnswerSendsWaitingAnswersFirst(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusWorking)
	root := project(t, addr)
	if _, err := Answer(ctx, root, core, ticket.Human, asking, "First."); err != nil {
		t.Fatal(err)
	}
	// The worker asks again before the first answer reached it, then goes idle.
	if _, _, err := ticket.Transition(root, ticket.Request{ID: asking, To: ticket.NeedsInput, Actor: ticket.Worker}); err != nil {
		t.Fatal(err)
	}
	_ = core.SetStatus(addr, &hc.Status{State: hc.StatusIdle})
	res, err := Answer(ctx, root, core, ticket.Human, asking, "Second.")
	if err != nil || !res.Delivered {
		t.Fatalf("%+v, %v", res, err)
	}
	if sent := core.Sent(addr); len(sent) != 1 || !strings.Contains(sent[0], "First.\n\nSecond.") {
		t.Errorf("sent %q", sent)
	}
	if pending(t, root, asking) != "" {
		t.Error("answers still waiting")
	}
}

func TestReadyFailRetry(t *testing.T) {
	root := project(t, "")
	draft := ticket.ID{Feature: 1, Number: 1}
	if _, err := Retry(root, ticket.Human, draft); err == nil || !strings.Contains(err.Error(), "is draft, not failed") {
		t.Errorf("retry a draft: %v", err)
	}
	if ev, err := Ready(root, ticket.Human, draft); err != nil || ev.To != "ready" {
		t.Fatalf("ready: %+v, %v", ev, err)
	}
	if _, err := Ready(root, ticket.Human, draft); err == nil {
		t.Error("ready twice")
	}
	if ev, err := Fail(root, ticket.Human, draft, "from the board"); err != nil || ev.To != "failed" || ev.Detail != "from the board" {
		t.Fatalf("fail: %+v, %v", ev, err)
	}
	if ev, err := Retry(root, ticket.Human, draft); err != nil || ev.From != "failed" || ev.To != "ready" || ev.Detail != RetryDetail {
		t.Fatalf("retry: %+v, %v", ev, err)
	}
}

func TestLog(t *testing.T) {
	ts := time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local)
	evs := []events.Event{
		{TS: ts, Ticket: "00001/03", From: "ready", To: "in-progress", Actor: "rotor", Detail: "worker t1"},
		{TS: ts, Ticket: "00001/02", From: "ready", To: "in-progress", Actor: "rotor"},
		{TS: ts.Add(time.Minute), Ticket: "00001/03", Actor: "human", Detail: "answer relayed\nto t1"},
	}
	got := Log(evs, asking)
	if len(got) != 2 || got[0] != evs[0] || got[1] != evs[2] {
		t.Fatalf("Log = %+v", got)
	}
	want := []string{
		"ready → in-progress  rotor: worker t1",
		"human: answer relayed …",
	}
	for i, e := range got {
		if s := FormatEvent(e); s != want[i] {
			t.Errorf("FormatEvent = %q, want %q", s, want[i])
		}
	}
}

func TestFocus(t *testing.T) {
	ctx := t.Context()
	a := apptest.New()
	if headless, err := Focus(ctx, a, "t3"); err != nil || headless {
		t.Fatalf("app: headless %v, %v", headless, err)
	}
	if got := a.Focused(); !slices.Equal(got, []string{"t3"}) {
		t.Errorf("focused %v", got)
	}
	a.SetUnavailable(true)
	if headless, err := Focus(ctx, a, "t3"); err != nil || !headless {
		t.Errorf("no window: headless %v, %v", headless, err)
	}
	if headless, err := Focus(ctx, nil, "t3"); err != nil || !headless {
		t.Errorf("no app: headless %v, %v", headless, err)
	}
	a.SetUnavailable(false)
	a.Fail("agent.focus", errors.New("boom"))
	if _, err := Focus(ctx, a, "t3"); err == nil {
		t.Error("app error swallowed")
	}
	if _, err := Focus(ctx, a, ""); err == nil {
		t.Error("focus without a worker")
	}
	if cmd := AttachCommand("t3"); !slices.Equal(cmd.Args, []string{"hc", "attach", "t3"}) {
		t.Errorf("attach %v", cmd.Args)
	}
}

// crash runs fn and recovers the panic a test hook throws to stop rotor mid-step. It fails t unless
// fn panicked.
func crash(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("no crash")
		}
	}()
	fn()
}

func crashAfterSend(core *hctest.Fake) {
	core.After("terminal.send", func(hctest.Call) { panic("rotor dies") })
}

func assertNotWaiting(t *testing.T, root string, id ticket.ID) {
	t.Helper()
	if p := pending(t, root, id); p != "" {
		t.Errorf("answer still waiting: %q", p)
	}
	if to, _ := ticket.SendingTo(ticket.AnswerPath(root, id)); to != "" {
		t.Errorf("answer still marked for %s", to)
	}
}

// Rotor dies after Answer relayed an answer (with an earlier one that was waiting) and before it
// cleared the waiting one: the reconciler's next pass doesn't send it again.
func TestAnswerCrashAfterSendRelaysOnce(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusIdle)
	root := project(t, addr)
	unlock, _ := ticket.Lock(root)
	_ = ticket.SaveAnswer(root, asking, "First.")
	unlock()

	crashAfterSend(core)
	crash(t, func() { _, _ = Answer(ctx, root, core, ticket.Human, asking, "Second.") })
	core.After("terminal.send", nil)

	got := DeliverAnswers(ctx, root, core)
	if len(got) != 1 || got[0].Err != nil || got[0].Detail != "answer already relayed to worker "+addr {
		t.Errorf("restart: %+v", got)
	}
	if sent := core.Sent(addr); len(sent) != 1 || !strings.Contains(sent[0], "First.\n\nSecond.") {
		t.Errorf("sent %q", sent)
	}
	assertNotWaiting(t, root, asking)
}

// Rotor dies after the reconciler relayed a waiting answer and before it cleared it: the next pass
// (after a restart) doesn't send it again.
func TestDeliverAnswersCrashAfterSendRelaysOnce(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusWorking)
	root := project(t, addr)
	if _, err := Answer(ctx, root, core, ticket.Human, asking, "First."); err != nil {
		t.Fatal(err)
	}
	if to, _ := ticket.SendingTo(ticket.AnswerPath(root, asking)); to != "" {
		t.Errorf("busy relay left a mark for %s", to)
	}
	_ = core.SetStatus(addr, &hc.Status{State: hc.StatusIdle})

	crashAfterSend(core)
	crash(t, func() { DeliverAnswers(ctx, root, core) })
	core.After("terminal.send", nil)

	got := DeliverAnswers(ctx, root, core)
	if len(got) != 1 || got[0].Err != nil || got[0].Detail != "answer already relayed to worker "+addr {
		t.Errorf("restart: %+v", got)
	}
	if sent := core.Sent(addr); len(sent) != 1 || !strings.Contains(sent[0], "First.") {
		t.Errorf("sent %q", sent)
	}
	assertNotWaiting(t, root, asking)
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("third pass: %+v", got)
	}
}

// A waiting answer marked for a terminal that never came up (rotor died between marking and
// sending to a worker since replaced) goes to the ticket's worker.
func TestDeliverAnswersResendsToUnbootedMark(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusIdle)
	root := project(t, addr)
	unlock, _ := ticket.Lock(root)
	_ = ticket.SaveAnswer(root, working, "Use flock.")
	_ = ticket.MarkSending(ticket.AnswerPath(root, working), "t99")
	unlock()

	got := DeliverAnswers(ctx, root, core)
	if len(got) != 1 || got[0].Err != nil || got[0].Detail != "answer relayed to worker "+addr {
		t.Errorf("%+v", got)
	}
	if sent := core.Sent(addr); len(sent) != 1 || !strings.Contains(sent[0], "Use flock.") {
		t.Errorf("sent %q", sent)
	}
	assertNotWaiting(t, root, working)
}

// A relay that fails other than busy or gone may have gone in: the answer is not sent again.
func TestAnswerUnsureRelayNotRepeated(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusIdle)
	root := project(t, addr)
	core.Fail("terminal.send", errors.New("connection reset"))
	res, err := Answer(ctx, root, core, ticket.Human, asking, "Use flock.")
	if err != nil || res.Delivered || !res.Unsure ||
		res.String() != "answer may not have reached worker t1 (relay failed: connection reset); it is in the ticket and is not sent again" {
		t.Fatalf("%+v (%s), %v", res, res, err)
	}
	core.Fail("terminal.send", nil)
	got := DeliverAnswers(ctx, root, core)
	if len(got) != 1 || got[0].Detail != "answer already relayed to worker "+addr {
		t.Errorf("next pass: %+v", got)
	}
	if sent := core.Sent(addr); len(sent) != 0 {
		t.Errorf("sent again: %q", sent)
	}
	assertNotWaiting(t, root, asking)
}
