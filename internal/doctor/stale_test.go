package doctor

import (
	"errors"
	"testing"
)

func TestCheckStale(t *testing.T) {
	for _, tc := range []struct {
		name   string
		s      Stale
		err    error
		level  Level
		detail string
		fix    string
	}{
		{"none", Stale{}, nil, Pass, "none", ""},
		{"none without a core", Stale{NoTerminals: true}, nil, Pass, "none; terminals not checked (no herdr core)", ""},
		{"counts", Stale{Counts: []StaleCount{{"job leftovers", 2, 0}, {"orphan worktree", 1, 1}}}, nil, Warn,
			"2 job leftovers, 1 orphan worktree (1 unsafe)", StaleFix},
		{"error", Stale{}, errors.New("git broke"), Warn, "can't look for them: git broke", "run `rotor reap --stale` to see why"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckStale(tc.s, tc.err)
			if r.Name != "stale worktrees" || r.Level != tc.level || r.Detail != tc.detail || r.Fix != tc.fix {
				t.Errorf("CheckStale = %+v", r)
			}
		})
	}
}
