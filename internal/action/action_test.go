package action

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// worker starts a worker terminal in core with status state ("" for none yet).
func worker(t *testing.T, core *hctest.Fake, state string) string {
	t.Helper()
	term, err := core.Run(t.Context(), hc.RunParams{Name: "rotor-00005"})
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

func TestReady(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, ".scratch/rotor-00001/issues/01-draft.md", "---\ntitle: Draft\nstatus: draft\n---\n\nBody.\n")
	draft := ticket.ID{Feature: 1, Number: 1}
	if ev, err := Ready(root, ticket.Human, draft); err != nil || ev.To != "ready" {
		t.Fatalf("ready: %+v, %v", ev, err)
	}
	if _, err := Ready(root, ticket.Human, draft); err == nil {
		t.Error("ready twice")
	}
}

func TestLog(t *testing.T) {
	ts := time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local)
	evs := []events.Event{
		{TS: ts, Ticket: "00001/03", From: "ready", To: "done", Actor: "worker", Detail: "did it"},
		{TS: ts, Ticket: "00001/02", From: "ready", To: "done", Actor: "worker"},
		{TS: ts.Add(time.Minute), Ticket: "00001/03", Actor: "human", Detail: "looked\nat it"},
	}
	got := Log(evs, ticket.ID{Feature: 1, Number: 3})
	if len(got) != 2 || got[0] != evs[0] || got[1] != evs[2] {
		t.Fatalf("Log = %+v", got)
	}
	want := []string{
		"ready → done  worker: did it",
		"human: looked …",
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

func TestAnswerText(t *testing.T) {
	if s, err := AnswerText("  Use flock.\n"); err != nil || s != "Use flock." {
		t.Errorf("AnswerText = %q, %v", s, err)
	}
	if _, err := AnswerText(" \n\t "); !errors.Is(err, ErrEmptyAnswer) {
		t.Errorf("empty: %v", err)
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
