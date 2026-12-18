package director_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/goal"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func facts(mod func(*director.Facts)) director.Facts {
	f := director.Facts{
		Slug: "port", Now: t0,
		Goal:  goal.Frontmatter{Status: goal.Active, Budget: goal.Budget{Total: 100}, Measure: &goal.Measure{Command: "just measure"}},
		Ready: 2, Share: 2, Head: "aaa",
		Measures: []goal.Point{{Head: "aaa", TS: t0.Add(-time.Hour), Passing: 10, Total: 100}},
		Last: director.LastTick{N: 3, State: director.TickDone, Started: t0.Add(-30 * time.Minute), Ended: t0.Add(-20 * time.Minute),
			Since: t0.Add(-30 * time.Minute)},
	}
	mod(&f)
	return f
}

func plan(f director.Facts) string {
	d := director.PlanGoal(f)
	var parts []string
	for _, a := range d.Actions {
		s := string(a.Kind)
		if a.Kind == director.Hold {
			s += ":" + string(a.Hold)
		}
		if a.Retry {
			s += ":retry"
		}
		parts = append(parts, s)
	}
	for _, w := range d.Waiting {
		parts = append(parts, "wait:"+strings.SplitN(w.Reason, ":", 2)[0])
	}
	return strings.Join(parts, " ")
}

func TestPlanGoal(t *testing.T) {
	done := func(ago time.Duration) director.Trigger {
		return director.Trigger{Kind: director.JobDone, Job: "00101", At: t0.Add(-ago)}
	}
	for _, tc := range []struct {
		name string
		mod  func(*director.Facts)
		want string
	}{
		{"nothing happened", func(*director.Facts) {}, ""},
		{"first tick starts at once", func(f *director.Facts) { f.Last = director.LastTick{} }, "tick"},
		{"a job finished: settles for the quiet window", func(f *director.Facts) { f.Pending = []director.Trigger{done(time.Minute)} }, "wait:tick settling"},
		{"settled: ticks", func(f *director.Facts) { f.Pending = []director.Trigger{done(3 * time.Minute)} }, "tick"},
		{"settled but within the gap since the last tick", func(f *director.Facts) {
			f.Pending = []director.Trigger{done(3 * time.Minute)}
			f.Last.Ended = t0.Add(-2 * time.Minute)
		}, "wait:tick waits out the gap"},
		{"a new trigger restarts the quiet window", func(f *director.Facts) {
			f.Pending = []director.Trigger{done(10 * time.Minute), {Kind: director.JobFailed, Job: "00102", At: t0.Add(-30 * time.Second)}}
		}, "wait:tick settling"},
		{"a low queue alone after a tick doesn't fire again", func(f *director.Facts) { f.Ready = 0 }, ""},
		{"a running tick coalesces triggers", func(f *director.Facts) {
			f.Pending = []director.Trigger{done(10 * time.Minute)}
			f.Last.State = director.TickRunning
		}, ""},
		{"a stop trigger isn't delayed by a running tick", func(f *director.Facts) {
			f.Last.State = director.TickRunning
			f.Spend = 100.5
		}, "goal-hold:budget"},
		{"budget warning once", func(f *director.Facts) { f.Spend = 85 }, "goal-warn"},
		{"budget warning already logged", func(f *director.Facts) { f.Spend, f.Warned = 85, true }, ""},
		{"regression after a merge holds", func(f *director.Facts) {
			f.Measures = append(f.Measures, goal.Point{Head: "bbb", TS: t0.Add(-time.Minute), Passing: 9, Total: 100})
			f.Head = "bbb"
		}, "goal-hold:regressed"},
		{"a crashed measure is no regression", func(f *director.Facts) {
			f.Measures = append(f.Measures, goal.Point{Head: "bbb", TS: t0.Add(-time.Minute), Err: "timed out after 15m"})
			f.Head = "bbb"
		}, ""},
		{"a merge moved the head: measure it", func(f *director.Facts) { f.Head = "ccc" }, "measure"},
		{"measure moved after the last tick wakes one", func(f *director.Facts) {
			f.Measures = append(f.Measures, goal.Point{Head: "bbb", TS: t0.Add(-5 * time.Minute), Passing: 12, Total: 100})
			f.Head = "bbb"
		}, "tick"},
		{"failures in a row hold", func(f *director.Facts) { f.FailStreak = 3 }, "goal-hold:failures"},
		{"no progress in N merged jobs holds", func(f *director.Facts) { f.DoneSinceBest = 5 }, "goal-hold:stalled"},
		{"no progress in $X holds", func(f *director.Facts) { f.SpendSinceBest = 25 }, "goal-hold:stalled"},
		{"no stall triggers without a measure", func(f *director.Facts) { f.Goal.Measure, f.DoneSinceBest = nil, 9 }, ""},
		{"job cap reached with nothing ready", func(f *director.Facts) {
			f.Created, f.Ready, f.Goal.QueueDepth = 50, 0, 1
			f.Pending = []director.Trigger{done(10 * time.Minute)}
		}, "goal-hold:job-cap"},
		{"a failed tick is retried with its triggers at once", func(f *director.Facts) {
			f.Last.State, f.Last.Ended = director.TickFailed, t0
		}, "tick:retry"},
		{"a failed retry holds the goal", func(f *director.Facts) { f.Last.State, f.Last.Retry = director.TickFailed, true }, "goal-hold:tick-failed"},
		{"a refused tick waits for the account hold, no retry spent", func(f *director.Facts) {
			f.Last.State, f.Paused = director.TickRefused, true
		}, "wait:paused or limited"},
		{"a refused tick reruns once the hold lifts", func(f *director.Facts) { f.Last.State = director.TickRefused }, "tick"},
		{"paused: settled triggers wait", func(f *director.Facts) {
			f.Pending, f.Paused = []director.Trigger{done(10 * time.Minute)}, true
		}, "wait:paused or limited"},
		{"held: nothing", func(f *director.Facts) { f.Goal.Status, f.Spend = goal.Held, 500 }, ""},
		// Beyond the spike's cases.
		{"a tick that ended is collected", func(f *director.Facts) {
			f.Last.State = director.TickEnded
			f.Pending = []director.Trigger{done(10 * time.Minute)}
		}, "tick-collect"},
		{"a held goal's ended tick is still collected", func(f *director.Facts) {
			f.Goal.Status, f.Last.State = goal.Held, director.TickEnded
		}, "tick-collect"},
		{"a regression before the goal resumed doesn't hold it again", func(f *director.Facts) {
			f.Measures = append(f.Measures, goal.Point{Head: "bbb", TS: t0.Add(-time.Hour / 2), Passing: 9, Total: 100})
			f.Head, f.Resumed = "bbb", t0.Add(-time.Minute)
		}, ""},
		{"a negative stop threshold is off", func(f *director.Facts) {
			f.Goal.Stop.Failures, f.FailStreak = -1, 9
		}, ""},
		{"no budget, no budget triggers", func(f *director.Facts) { f.Goal.Budget.Total, f.Spend = 0, 1000 }, ""},
		{"no measure before the first tick", func(f *director.Facts) { f.Last, f.Head = director.LastTick{}, "ccc" }, "tick"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := plan(facts(tc.mod)); got != tc.want {
				t.Errorf("plan = %q, want %q", got, tc.want)
			}
		})
	}
}

// A tick's triggers settle from the latest one; the wait says until when, for Run's timer.
func TestPlanGoalWaitUntil(t *testing.T) {
	f := facts(func(f *director.Facts) {
		f.Pending = []director.Trigger{{Kind: director.JobDone, Job: "00101", At: t0.Add(-30 * time.Second)}}
	})
	d := director.PlanGoal(f)
	if len(d.Waiting) != 1 || !d.Waiting[0].Until.Equal(t0.Add(90*time.Second)) {
		t.Fatalf("waiting = %+v, want one until quiet after the trigger", d.Waiting)
	}
	f.Quiet = 10 * time.Second
	if got := plan(f); got != "tick" {
		t.Errorf("with quiet 10s: plan = %q, want tick", got)
	}
}
