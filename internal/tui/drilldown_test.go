package tui

import (
	"maps"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

func TestFeatureViewKeys(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40}, key("right"), key("right"), key("right"))
	if m.sel != ticket.FeatureID(4) {
		t.Fatalf("selected %s, want 00004", m.sel)
	}
	send(t, m, key("enter"))
	if m.viewing != 4 || m.viewIdx != 0 {
		t.Fatalf("enter: viewing %d at %d, want 00004 at the spec", m.viewing, m.viewIdx)
	}
	for _, step := range []struct {
		key string
		idx int
	}{{"j", 1}, {"j", 2}, {"j", 2}, {"k", 1}, {"down", 2}, {"up", 1}} {
		send(t, m, key(step.key))
		if m.viewIdx != step.idx {
			t.Fatalf("%s: at %d, want %d", step.key, m.viewIdx, step.idx)
		}
	}
	// Board keys don't move the board's cursor underneath.
	send(t, m, key("right"), key("d"))
	if m.sel != ticket.FeatureID(4) || m.showDone {
		t.Errorf("board keys leaked into the view: sel %s, showDone %v", m.sel, m.showDone)
	}
	send(t, m, key("esc"))
	if m.viewing != 0 || m.sel != ticket.FeatureID(4) {
		t.Errorf("esc: viewing %d, sel %s; want the board on 00004", m.viewing, m.sel)
	}
	// tab, not enter, toggles the detail pane.
	before := m.showDetail
	send(t, m, key("tab"))
	if m.showDetail == before || m.viewing != 0 {
		t.Errorf("tab: showDetail %v (was %v), viewing %d", m.showDetail, before, m.viewing)
	}
}

func TestGoldenFeatureView(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{{"feature_view", 160, 40}, {"feature_view_narrow", 80, 36}} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := mixed(t)
			send(t, m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m.sel = ticket.FeatureID(4)
			// Ticket 02 has a needs_revision verdict with a failed criterion.
			send(t, m, key("enter"), key("j"), key("j"))
			out := m.Render()
			checkSize(t, out, tc.w, tc.h)
			golden(t, tc.name, out)
			plain := ansi.Strip(out)
			for _, w := range []string{"spec", "02 Parallel graders", "1/2", "✗ graders run in parallel", "✓ it works",
				"needs_revision", "esc back"} {
				if !strings.Contains(plain, w) {
					t.Errorf("lacks %q", w)
				}
			}
		})
	}
}

func TestFeatureViewSpec(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	m.sel = ticket.FeatureID(1)
	send(t, m, key("enter"))
	plain := ansi.Strip(m.Render())
	for _, w := range []string{"─ 00001 Board shows features · in-progress", "in-progress · 11m · try 1/3", "branch rotor/00001-board"} {
		if !strings.Contains(plain, w) {
			t.Errorf("spec lacks %q:\n%s", w, plain)
		}
	}
}

func TestFeatureViewReload(t *testing.T) {
	m, _ := mixed(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	m.sel = ticket.FeatureID(4)
	send(t, m, key("enter"), key("j"))

	// A reload that keeps the feature keeps the view and the board's selection.
	f := m.files
	f.Features = maps.Clone(f.Features)
	send(t, m, FilesMsg{Files: f})
	if m.viewing != 4 || m.viewIdx != 1 || m.sel != ticket.FeatureID(4) {
		t.Errorf("reload: viewing %d at %d, sel %s", m.viewing, m.viewIdx, m.sel)
	}
	// One that removes it returns to the board.
	delete(f.Features, 4)
	send(t, m, FilesMsg{Files: f})
	if m.viewing != 0 {
		t.Errorf("feature removed: still viewing %d", m.viewing)
	}
	_ = m.Render()
}
