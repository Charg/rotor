package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

func hasHint(hints []string, h string) bool { return slices.Contains(hints, h) }

// p pauses and resumes through action.Pause and action.Resume. The PAUSED band says who paused and
// when, and whether the reconciler is still finishing an action.
func TestPauseKey(t *testing.T) {
	t.Setenv("USER", "chris")
	b := newActionBoard(t, Options{Reconciling: true})
	keys := func() []string { return b.helpHints() } // what the help overlay shows
	if !hasHint(keys(), "p pause") {
		t.Errorf("hints %v", keys())
	}
	b.keys(t, "?")
	x, y := at(t, b.Model, "p      pause", 0)
	click(t, b.Model, x, y) // the help's entry acts as the key
	b.wantNotice(t, "paused by chris at ", false)
	if s, ok, _ := pause.Read(b.root); !ok || s.By != "chris" {
		t.Fatalf("flag %+v %v", s, ok)
	}
	b.reload(t)
	if s := b.screen(); !strings.Contains(s, "PAUSED  paused by chris at ") || !strings.Contains(s, "idle: safe to quit") {
		t.Errorf("no PAUSED band:\n%s", s)
	}
	if !hasHint(keys(), "p resume") {
		t.Errorf("paused hints %v", keys())
	}

	send(t, b.Model, ProgressMsg{Action: reconcile.Action{Kind: reconcile.Dispatch, ID: ticket.JobID(4)}, Running: true})
	if s := b.screen(); !strings.Contains(s, "finishing: dispatch 00004") || strings.Contains(s, "safe to quit") {
		t.Errorf("band while dispatching:\n%s", s)
	}
	send(t, b.Model, ProgressMsg{Action: reconcile.Action{Kind: reconcile.Dispatch, ID: ticket.JobID(4)}})
	if s := b.screen(); !strings.Contains(s, "idle: safe to quit") {
		t.Errorf("band after the dispatch:\n%s", s)
	}

	b.keys(t, "p")
	b.wantNotice(t, "resumed", false)
	b.reload(t)
	if _, ok, _ := pause.Read(b.root); ok || strings.Contains(b.screen(), "PAUSED") {
		t.Errorf("still paused:\n%s", b.screen())
	}
}

func TestPauseKeyReadOnly(t *testing.T) {
	b := newActionBoard(t, Options{ReadOnly: true})
	if hints := b.boardHints(); len(hints) != 0 {
		t.Errorf("read-only hints %v", hints)
	}
	b.keys(t, "p")
	b.wantNotice(t, "p: read-only board", true)
	if _, ok, _ := pause.Read(b.root); ok {
		t.Error("read-only board paused")
	}
}

// q while the reconciler executes an action asks first; idle, it quits at once.
func TestQuitDuringAction(t *testing.T) {
	m := newModel(nil, Options{Reconciling: true})
	send(t, m, ProgressMsg{Action: reconcile.Action{Kind: reconcile.Dispatch, ID: ticket.JobID(4)}, Running: true})
	_, cmd := m.Update(key("q"))
	if cmd != nil || m.mode != modeConfirm || m.confirm.prompt != "dispatch 00004 is in progress; quit anyway?" {
		t.Fatalf("q during dispatch: mode %v prompt %q", m.mode, m.confirm.prompt)
	}
	if _, cmd := m.Update(key("n")); cmd != nil {
		t.Error("n quit")
	}
	m.Update(key("q"))
	if _, cmd := m.Update(key("y")); cmd == nil {
		t.Fatal("y: no quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("y: want tea.Quit")
	}

	send(t, m, ProgressMsg{Action: reconcile.Action{Kind: reconcile.Dispatch, ID: ticket.JobID(4)}})
	_, cmd = m.Update(key("q"))
	if cmd == nil {
		t.Fatal("q when idle: no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("q when idle: want tea.Quit")
	}
}

// Under the account hold the board shows a LIMITED band and p offers and runs resume
// (action.Resume), which lowers the hold.
func TestLimitedBandAndResume(t *testing.T) {
	b := newActionBoard(t, Options{})
	a := limit.Agent{Terminal: "w1", Role: hc.RoleWorker, Job: "00004", Turn: 2}
	if _, err := limit.Raise(b.root, cost.Refused{Kind: cost.RefusalLimit, RateLimitType: "five_hour"}, a, limit.Backoff{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	b.reload(t)
	if s := b.screen(); !strings.Contains(s, "LIMITED") || !strings.Contains(s, "usage limit (five_hour)") {
		t.Errorf("no LIMITED band:\n%s", s)
	}
	if !hasHint(b.boardHints(), "p resume") {
		t.Errorf("limited hints %v", b.boardHints())
	}
	b.keys(t, "p")
	b.reload(t)
	if s, err := limit.Read(b.root); err != nil || s.Up() {
		t.Errorf("hold after p = %+v, %v", s, err)
	}
	if strings.Contains(b.screen(), "LIMITED") {
		t.Errorf("band still shown:\n%s", b.screen())
	}
	if _, ok, _ := pause.Read(b.root); ok {
		t.Error("p paused instead of resuming")
	}
}
