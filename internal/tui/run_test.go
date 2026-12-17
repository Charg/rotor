package tui

import "testing"

// A write under goals/ (a goal's goal.md, notes or steering notes) reloads the board.
func TestRelevantGoals(t *testing.T) {
	for p, want := range map[string]bool{
		"/r/goals":                    true,
		"/r/goals/parser/goal.md":     true,
		"/r/goals/parser/steering.md": true,
		"/r/goalsx/a":                 false,
	} {
		if got := relevant("/r", p); got != want {
			t.Errorf("relevant(%s) = %v, want %v", p, got, want)
		}
	}
}
