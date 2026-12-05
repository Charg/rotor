package tui

import (
	"errors"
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
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestGoldenReconciler(t *testing.T) {
	m := newModel(hctest.New(), Options{Reconciling: true})
	t1 := tk(t, 1, 1, "rotor", "Ticket model", "ready", "", fmt.Sprintf(body, "01"))
	t2 := tk(t, 2, 1, "machine", "Transitions", "ready", "", fmt.Sprintf(body, "01"))
	f := files(t1, t2)
	f.Jobs = map[int]*job.Job{
		1: spec(t, 1, "rotor", "Ticket model", "status: in-progress\n", t1),
		2: spec(t, 2, "machine", "State machine", "status: ready\n", t2),
	}
	f.Since[ticket.JobID(1)] = now.Add(-7 * time.Minute)
	f.Since[ticket.JobID(2)] = now.Add(-14 * time.Minute)
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 16}, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	before := ansi.Strip(m.Render())
	if !strings.Contains(before, "reconciler starting") {
		t.Errorf("no starting line before the first pass:\n%s", before)
	}

	id := ticket.JobID
	send(t, m, ReconcileMsg{Pass: reconcile.Pass{
		At: now.Add(-3 * time.Second),
		Done: []reconcile.Outcome{
			{Kind: reconcile.Reap, ID: id(5)},
			{Kind: reconcile.Dispatch, ID: id(3), Err: errors.New("boom\nmore")},
		},
		Next:    []reconcile.Action{{Kind: reconcile.Redispatch, ID: id(1), Reason: "worker t1 is gone"}},
		Waiting: []reconcile.Wait{{ID: id(2), Reason: "max_workers (1) reached"}},
	}})
	send(t, m, NoticeMsg{Text: "focused worker t1 in the app"})
	out := m.Render()
	checkSize(t, out, 140, 16)
	golden(t, "reconciler", out)
	// The status bar holds the notice and the reconciler; nothing of the reconciler sits between
	// the detail pane and the footer.
	lines := strings.Split(ansi.Strip(out), "\n")
	bar := lines[len(lines)-1]
	if !strings.HasPrefix(bar, "focused worker t1 in the app") || !strings.Contains(bar, "reconciler last pass") {
		t.Errorf("status bar %q", bar)
	}
	for _, l := range lines[:len(lines)-1] {
		if strings.Contains(l, "reconciler") || strings.Contains(l, "next:") || strings.Contains(l, "focused worker") {
			t.Errorf("global state above the status bar: %q", l)
		}
	}

	send(t, m, ReconcileMsg{Pass: reconcile.Pass{At: now, Err: errors.New("core: connection refused")}})
	if got := ansi.Strip(m.Render()); !strings.Contains(got, "failed: core: connection refused") ||
		!strings.Contains(got, "next: nothing") {
		t.Errorf("failed pass not shown:\n%s", got)
	}
}

func TestReadOnlyBoardShowsNoReconciler(t *testing.T) {
	m := newModel(hctest.New(), Options{ReadOnly: true})
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 16}, FilesMsg{Files: files()})
	if out := ansi.Strip(m.Render()); strings.Contains(out, "reconciler") {
		t.Errorf("read-only board shows a reconciler:\n%s", out)
	}
}

// Every board reads the reconciler's last decision from its record, whether or not it hosts the
// reconciler; a corrupt record is a warning, not a failure.
func TestLoadFilesDecision(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, ".scratch/rotor-00001/issues/01-one.md", "One", "ready")
	f, err := LoadFiles(root)
	if err != nil || f.Err != nil || f.Decision != nil {
		t.Fatalf("no record: decision %+v, %v / %v", f.Decision, err, f.Err)
	}
	testutil.WriteFile(t, root, ".rotor/reconcile/last.json", `{
  "at": "2026-01-02T15:00:00Z",
  "checked": "2026-01-02T15:01:00Z",
  "waiting": [{"id": "00002", "kind": "overlap", "on": ["00001"], "paths": ["internal/tui/**"],
    "reason": "touches overlap 00001", "since": "2026-01-02T14:50:00Z"}],
  "next": ["dispatch 00003"]
}`)
	f, err = LoadFiles(root)
	if err != nil || f.Err != nil {
		t.Fatalf("LoadFiles: %v / %v", err, f.Err)
	}
	w, ok := f.Decision.Wait(ticket.JobID(2))
	if !ok || w.Kind != reconcile.WaitOverlap || len(w.On) != 1 || w.On[0] != ticket.JobID(1) ||
		w.Paths[0] != "internal/tui/**" || w.Since.IsZero() || f.Decision.Next[0] != "dispatch 00003" {
		t.Errorf("decision = %+v", f.Decision)
	}

	testutil.WriteFile(t, root, ".rotor/reconcile/last.json", "{oops")
	f, err = LoadFiles(root)
	if err != nil || f.Err == nil || f.Decision != nil || f.Store.Get(ticket.ID{Job: 1, Number: 1}) == nil {
		t.Errorf("corrupt record: decision %+v, %v / %v", f.Decision, err, f.Err)
	}
}
