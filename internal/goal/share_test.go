package goal_test

import (
	"maps"
	"testing"

	"github.com/Charg/rotor/internal/goal"
)

func TestShares(t *testing.T) {
	const adhoc = goal.AdHoc
	for _, tc := range []struct {
		max    int
		weight map[string]int
		want   map[string]int
	}{
		{4, map[string]int{"a": 3, adhoc: 1}, map[string]int{"a": 3, adhoc: 1}},
		{2, map[string]int{"a": 1, adhoc: 1}, map[string]int{"a": 1, adhoc: 1}},
		// More goals than slots: the ties go by name, ad-hoc first; b only borrows.
		{2, map[string]int{"a": 1, "b": 1, adhoc: 1}, map[string]int{"a": 1, "b": 0, adhoc: 1}},
		// Exact shares: no remainder to hand out.
		{3, map[string]int{"a": 2, "b": 2, adhoc: 2}, map[string]int{"a": 1, "b": 1, adhoc: 1}},
		{5, map[string]int{"a": 2, "b": 1}, map[string]int{"a": 3, "b": 2}},
		{4, map[string]int{"a": 1, "b": 2, adhoc: 1}, map[string]int{"a": 1, "b": 2, adhoc: 1}},
		// Equal remainders (2 each): the heavier goal gets the slot.
		{2, map[string]int{"a": 1, "b": 3}, map[string]int{"a": 0, "b": 2}},
		{3, map[string]int{"a": 0, adhoc: 1}, map[string]int{"a": 0, adhoc: 3}},
		{0, map[string]int{"a": 1}, map[string]int{"a": 0}},
	} {
		if got := goal.Shares(tc.max, tc.weight); !maps.Equal(got, tc.want) {
			t.Errorf("Shares(%d, %v) = %v, want %v", tc.max, tc.weight, got, tc.want)
		}
	}
}

func TestWeights(t *testing.T) {
	g := func(slug string, s goal.Status, w int) *goal.Goal {
		return &goal.Goal{Slug: slug, Status: s, Weight: w}
	}
	if got := goal.Weights([]*goal.Goal{g("d", goal.Draft, 2), g("x", goal.Done, 1)}, 1); got != nil {
		t.Errorf("Weights without a running goal = %v, want nil", got)
	}
	got := goal.Weights([]*goal.Goal{g("a", goal.Active, 3), g("h", goal.Held, 0), g("c", goal.Confirm, 1),
		g("d", goal.Draft, 2), g("x", goal.Abandoned, 1)}, 2)
	want := map[string]int{"a": 3, "h": 1, "c": 1, goal.AdHoc: 2}
	if !maps.Equal(got, want) {
		t.Errorf("Weights = %v, want %v", got, want)
	}
}
