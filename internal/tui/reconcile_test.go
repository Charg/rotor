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
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

func TestGoldenReconciler(t *testing.T) {
	m := newModel(hctest.New(), Options{Reconciling: true})
	f := files(
		tk(t, 1, 1, "rotor", "Ticket model", "in-progress", "", fmt.Sprintf(body, "01")),
		tk(t, 1, 2, "rotor", "State machine", "ready", "", fmt.Sprintf(body, "02")),
	)
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 16}, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	before := ansi.Strip(m.Render())
	if !strings.Contains(before, "reconciler starting") {
		t.Errorf("no starting line before the first pass:\n%s", before)
	}

	id := func(n int) ticket.ID { return ticket.ID{Feature: 1, Number: n} }
	send(t, m, ReconcileMsg{Pass: reconcile.Pass{
		At: now.Add(-3 * time.Second),
		Done: []reconcile.Outcome{
			{Kind: reconcile.Reap, ID: id(5)},
			{Kind: reconcile.Dispatch, ID: id(3), Err: errors.New("boom\nmore")},
		},
		Next:    []reconcile.Action{{Kind: reconcile.Redispatch, ID: id(1), Reason: "worker t1 is gone"}},
		Waiting: []reconcile.Wait{{ID: id(2), Reason: "max_workers (1) reached"}},
	}})
	out := m.Render()
	checkSize(t, out, 140, 16)
	golden(t, "reconciler", out)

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
