package tui

import "testing"

// A write under goals/ (a goal's goal.md, notes or steering notes) or under a director's records
// reloads the board.
func TestRelevantGoals(t *testing.T) {
	for p, want := range map[string]bool{
		"/r/goals":                    true,
		"/r/goals/parser/goal.md":     true,
		"/r/goals/parser/steering.md": true,
		"/r/goalsx/a":                 false,
		// The directors' records: a tick, a collected tick, the measure history.
		"/r/state/director/parser/tick.json":       true,
		"/r/state/director/parser/ticks/0003.json": true,
		"/r/state/director/parser/measure.jsonl":   true,
		"/r/state/directorx/a":                     false,
	} {
		if got := relevant("/r", p); got != want {
			t.Errorf("relevant(%s) = %v, want %v", p, got, want)
		}
	}
}
