package reconcile

import (
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ticket"
)

// Each failed job whose PR is due a check gets one, whatever holds agents back, and Wake is when
// the next one comes due.
func TestPlanWatchFailed(t *testing.T) {
	const pr = "pr: \"https://github.com/o/r/pull/1\""
	soon, later := now.Add(3*time.Minute), now.Add(8*time.Minute)
	for _, tc := range []struct {
		name  string
		state func(*State)
		want  []string
		wake  time.Time
	}{
		{name: "due", want: []string{"watch-failed 00001", "watch-failed 00002"}, wake: soon},
		{name: "none due", state: func(s *State) { s.FailedChecks[fid(1)], s.FailedChecks[fid(2)] = later, later }, wake: soon},
		{name: "no merge hook", state: func(s *State) { s.Merging = false }},
		{name: "paused", state: func(s *State) { s.Paused = true },
			want: []string{"watch-failed 00001", "watch-failed 00002"}, wake: soon},
		{name: "account hold", state: func(s *State) { s.Limit = limit.State{Kind: cost.RefusalLimit, Lifts: now.Add(time.Hour)} },
			want: []string{"watch-failed 00001", "watch-failed 00002"}, wake: soon},
		{name: "backed off", state: func(s *State) { s.Backoff = map[ticket.ID]time.Time{fid(1): now.Add(time.Minute)} },
			want: []string{"watch-failed 00002"}, wake: now.Add(time.Minute)},
		{name: "backed off past its check", state: func(s *State) { s.Backoff = map[ticket.ID]time.Time{fid(3): later} },
			want: []string{"watch-failed 00001", "watch-failed 00002"}, wake: later},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fstate(3,
				ft(t, 1, ticket.Failed, pr),
				ft(t, 2, ticket.Failed, pr),
				ft(t, 3, ticket.Failed, pr),
				ft(t, 4, ticket.Failed, ""),
				ft(t, 5, ticket.Draft, pr),
			)
			s.Merging = true
			// 00001 was never checked, 00002 comes due just now; 00004 has no PR to check.
			s.FailedChecks = map[ticket.ID]time.Time{fid(1): {}, fid(2): now, fid(3): soon}
			if tc.state != nil {
				tc.state(&s)
			}
			d := Decide(s)
			if got := render(d.Actions); !slices.Equal(got, tc.want) {
				t.Errorf("actions = %q, want %q", got, tc.want)
			}
			if !d.Wake.Equal(tc.wake) {
				t.Errorf("wake = %v, want %v", d.Wake, tc.wake)
			}
		})
	}
	if WatchFailed.mayStartAgent() {
		t.Error("watch-failed counts as starting an agent")
	}
}

// Run wakes for the earlier of a goal's wait ending and a failed-PR check coming due.
func TestNextWake(t *testing.T) {
	soon, later := now.Add(time.Minute), now.Add(time.Hour)
	for _, tc := range []struct {
		name             string
		goal, wake, want time.Time
	}{
		{name: "neither"},
		{name: "only a goal", goal: soon, want: soon},
		{name: "only a check", wake: soon, want: soon},
		{name: "goal earlier", goal: soon, wake: later, want: soon},
		{name: "check earlier", goal: later, wake: soon, want: soon},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Pass{Wake: tc.wake}
			if !tc.goal.IsZero() {
				p.Goals = []Wait{{Goal: "g", Until: tc.goal}}
			}
			at, ok := nextWake(p, now)
			if ok != !tc.want.IsZero() || !at.Equal(tc.want) {
				t.Errorf("nextWake = %v, %v; want %v", at, ok, tc.want)
			}
		})
	}
}
