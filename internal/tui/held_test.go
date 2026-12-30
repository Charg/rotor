package tui

import (
	"fmt"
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

// heldBoard is a read-only board (no reconciler of its own) whose record holds 00002 back: its
// touches overlap in-progress 00001. 00003 is ready and not held.
func heldBoard(t *testing.T, checked time.Time) *Model {
	t.Helper()
	t1 := tk(t, 1, 1, "tui", "Cards", "ready", "touches: [\"internal/tui/**\"]\n", fmt.Sprintf(body, "01"))
	t2 := tk(t, 2, 1, "held", "Held display", "ready", "touches: [\"internal/tui/view.go\"]\n", fmt.Sprintf(body, "01"))
	t3 := tk(t, 3, 1, "free", "Docs", "ready", "touches: [\"docs/**\"]\n", fmt.Sprintf(body, "01"))
	f := files(t1, t2, t3)
	f.Jobs = map[int]*job.Job{
		1: spec(t, 1, "tui", "Board cards", "status: in-progress\n", t1),
		2: spec(t, 2, "held", "Show held work", "status: ready\n", t2),
		3: spec(t, 3, "free", "Write docs", "status: ready\n", t3),
	}
	for i := 1; i <= 3; i++ {
		f.Since[ticket.JobID(i)] = now.Add(-time.Duration(i) * 10 * time.Minute)
	}
	f.Decision = &reconcile.Record{At: checked.Add(-time.Minute), Checked: checked, Waiting: []reconcile.Wait{{
		ID: ticket.JobID(2), Kind: reconcile.WaitOverlap, On: []ticket.ID{ticket.JobID(1)},
		Paths: []string{"internal/tui/view.go"}, Reason: "touches overlap 00001", Since: now.Add(-5 * time.Minute),
	}}}
	m := newModel(hctest.New(), Options{ReadOnly: true})
	send(t, m, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	return m
}

// cardLineText is the state line of f's card, with its styles.
func cardLineText(m *Model, f *job.Job) string {
	line, _ := m.cardState(f)
	return line
}

func TestGoldenHeld(t *testing.T) {
	m := heldBoard(t, now.Add(-10*time.Second))
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 24})
	onKanban(m)
	if m.sel != ticket.JobID(2) {
		t.Fatalf("selected %s, want 00002", m.sel)
	}
	out := m.Render()
	checkSize(t, out, 140, 24)
	golden(t, "held", out)
	plain := ansi.Strip(out)
	for _, w := range []string{"READY 2 (1 held)", "⚠ held: touches o", "⚠ held 5m: touches overlap 00001"} {
		if !strings.Contains(plain, w) {
			t.Errorf("lacks %q", w)
		}
	}
	// tab expands the hold: what it waits on and the paths.
	send(t, m, key("tab"))
	plain = ansi.Strip(m.Render())
	for _, w := range []string{"00001 in-progress Board cards", "paths internal/tui/view.go"} {
		if !strings.Contains(plain, w) {
			t.Errorf("expanded lacks %q:\n%s", w, plain)
		}
	}
	send(t, m, key("tab"), key("tab"))
	// A ready job with no wait shows no held line.
	if card := cardText(m, m.files.Jobs[3]); strings.Contains(card, "held") {
		t.Errorf("unheld card:\n%s", card)
	}
	// Narrow: the one-line row carries it too.
	send(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	out = m.Render()
	golden(t, "held_narrow", out)
	if !strings.Contains(ansi.Strip(out), "⚠ held: touches overlap 00001") {
		t.Errorf("narrow row lacks the held line:\n%s", ansi.Strip(out))
	}
}

func TestHeldStale(t *testing.T) {
	m := heldBoard(t, now.Add(-3*time.Minute))
	line := cardLineText(m, m.files.Jobs[2])
	if !strings.Contains(ansi.Strip(line), "⚠ held: touches overlap 00001 (stale)") {
		t.Errorf("stale held line %q", ansi.Strip(line))
	}
	if line != stDim.Render(ansi.Strip(line)) {
		t.Errorf("stale held line not dim: %q", line)
	}
	fresh := heldBoard(t, now.Add(-10*time.Second))
	if l := cardLineText(fresh, fresh.files.Jobs[2]); l != stHeld.Render("⚠ held: touches overlap 00001") {
		t.Errorf("fresh held line %q", l)
	}
}

// A board hosting the reconciler uses its own pass when that is newer than the record.
func TestHeldFromLivePass(t *testing.T) {
	m := heldBoard(t, now.Add(-time.Hour))
	send(t, m, ReconcileMsg{Pass: reconcile.Pass{At: now, Waiting: []reconcile.Wait{{
		ID: ticket.JobID(3), Kind: reconcile.WaitMaxWorkers, Reason: "max_workers (1) reached",
	}}}})
	if _, ok := m.state().Held(m.files.Jobs[2]); ok {
		t.Error("00002 still held: the newer pass doesn't hold it")
	}
	if got := ansi.Strip(cardLineText(m, m.files.Jobs[3])); got != "⚠ held: max_workers (1) reached" {
		t.Errorf("held line %q", got)
	}
}

// A slots hold shows its reason on the card.
func TestHeldSlots(t *testing.T) {
	m := heldBoard(t, now.Add(-time.Hour))
	send(t, m, ReconcileMsg{Pass: reconcile.Pass{At: now, Waiting: []reconcile.Wait{{
		ID: ticket.JobID(3), Kind: reconcile.WaitSlots, Reason: "no free slot in 1..4",
	}}}})
	if got := ansi.Strip(cardLineText(m, m.files.Jobs[3])); got != "⚠ held: no free slot in 1..4" {
		t.Errorf("held line %q", got)
	}
}

// A goal's share and a held goal show their reasons on the card, a share of 0 saying the goal runs
// only on borrowed slots.
func TestHeldGoal(t *testing.T) {
	for _, tc := range []struct {
		w    reconcile.Wait
		want string
	}{
		{reconcile.Wait{ID: ticket.JobID(3), Kind: reconcile.WaitShare, Goal: "port", Reason: reconcile.ShareReason("port", 2, 4, 1)},
			"⚠ held: goal port at its share (2 of 4 workers); 1 free slot owed to other goals"},
		{reconcile.Wait{ID: ticket.JobID(3), Kind: reconcile.WaitShare, Goal: "port", Reason: reconcile.ShareReason("port", 0, 2, 2)},
			"⚠ held: goal port has no share of its own (0 of 2 workers): it runs only on borrowed slots; 2 free slots owed to other goals"},
		{reconcile.Wait{ID: ticket.JobID(3), Kind: reconcile.WaitGoal, Goal: "port", Reason: "goal port held: budget"},
			"⚠ held: goal port held: budget"},
	} {
		m := heldBoard(t, now.Add(-time.Hour))
		send(t, m, ReconcileMsg{Pass: reconcile.Pass{At: now, Waiting: []reconcile.Wait{tc.w}}})
		if got := ansi.Strip(cardLineText(m, m.files.Jobs[3])); got != tc.want {
			t.Errorf("held line %q, want %q", got, tc.want)
		}
	}
}

// A leftover hold shows its short reason (the first unsafe leftover and the fix) on the card and in
// the callout, and the expanded pane lists every leftover.
func TestGoldenHeldLeftover(t *testing.T) {
	m := heldBoard(t, now.Add(-10*time.Second))
	m.files.Decision.Waiting = []reconcile.Wait{{
		ID: ticket.JobID(2), Kind: reconcile.WaitLeftover,
		Reason: "old worker t29j live: reap it (backed up), or fail and retry to resume",
		Left:   []string{"terminal t29j", "worktree /wt/00002", "branch rotor/00002-held"},
		Unsafe: []string{"terminal t29j is live", "branch has 3 commits"},
		Since:  now.Add(-5 * time.Minute),
	}}
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 30})
	m.sel = ticket.JobID(2)
	if got := ansi.Strip(cardLineText(m, m.files.Jobs[2])); got != "⚠ held: old worker t29j live: reap it (backed up), or fail and retry to resume" {
		t.Errorf("held line %q", got)
	}
	out := m.Render()
	checkSize(t, out, 160, 30)
	golden(t, "held_leftover", out)
	if plain := ansi.Strip(out); strings.Contains(plain, "terminal t29j is live") {
		t.Errorf("collapsed pane lists the leftovers:\n%s", plain)
	}
	send(t, m, key("tab"))
	out = m.Render()
	golden(t, "held_leftover_expanded", out)
	plain := ansi.Strip(out)
	for _, w := range []string{"left   terminal t29j", "       worktree /wt/00002", "       branch rotor/00002-held",
		"unsafe terminal t29j is live, branch has 3 commits"} {
		if !strings.Contains(plain, w) {
			t.Errorf("expanded pane lacks %q:\n%s", w, plain)
		}
	}
}
