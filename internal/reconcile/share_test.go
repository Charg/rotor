package reconcile

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ticket"
)

// gjob is job serial in status with its own touches (so jobs never overlap unless told to) and a
// live worker when active.
func gjob(t *testing.T, serial int, status ticket.Status, glob string) *job.Job {
	t.Helper()
	fm := ""
	if status != ticket.Ready {
		fm = fmt.Sprintf("worker: w%d", serial)
	}
	return touching(t, serial, status, fm, glob)
}

// goals is s with the given goal of each job (by serial) and weights.
func goals(s State, of map[int]string, weight map[string]int, held map[string]string) State {
	s.Goals = GoalFacts{On: true, Of: map[ticket.ID]string{}, Weight: weight, Held: held}
	for serial, g := range of {
		s.Goals.Of[fid(serial)] = g
	}
	for _, f := range s.Jobs {
		if f.Status != ticket.Ready {
			s = alive(s, f.Worker)
		}
	}
	return s
}

func shareDispatched(d Decision) []int {
	var out []int
	for _, a := range d.Actions {
		if a.Kind == Dispatch {
			out = append(out, a.ID.Job)
		}
	}
	return out
}

func shareWaits(d Decision) map[int]WaitKind {
	out := map[int]WaitKind{}
	for _, w := range d.Waiting {
		out[w.ID.Job] = w.Kind
	}
	return out
}

func TestDecideShares(t *testing.T) {
	even := map[string]int{"a": 1, goal.AdHoc: 1}
	for _, tc := range []struct {
		name   string
		max    int
		jobs   func(t *testing.T) []*job.Job
		of     map[int]string
		weight map[string]int
		held   map[string]string
		paused bool
		want   []int
		wait   map[int]WaitKind
	}{
		{
			name: "each goal gets its share, oldest first within it",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 1, ticket.Ready, "a1"), gjob(t, 2, ticket.Ready, "a2"), gjob(t, 3, ticket.Ready, "h3")}
			},
			of:     map[int]string{1: "a", 2: "a"},
			weight: even,
			want:   []int{1, 3},
			wait:   map[int]WaitKind{2: WaitShare},
		},
		{
			name: "an idle share is borrowed",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 1, ticket.Ready, "a1"), gjob(t, 2, ticket.Ready, "a2")}
			},
			of:     map[int]string{1: "a", 2: "a"},
			weight: even,
			want:   []int{1, 2},
			wait:   map[int]WaitKind{},
		},
		{
			name: "a borrowed slot goes back to its owner when it frees, before an older job of the borrower",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				// 1 is a's running job; a's borrowed one (2) has finished. 4 (a) is older than 5 (ad hoc).
				return []*job.Job{gjob(t, 1, ticket.InProgress, "a1"), gjob(t, 2, ticket.Done, "a2"),
					gjob(t, 4, ticket.Ready, "a4"), gjob(t, 5, ticket.Ready, "h5")}
			},
			of:     map[int]string{1: "a", 2: "a", 4: "a"},
			weight: even,
			want:   []int{5},
			wait:   map[int]WaitKind{4: WaitShare},
		},
		{
			name: "a borrower keeps its slot: no job is stopped to give it back",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 1, ticket.InProgress, "a1"), gjob(t, 2, ticket.Grading, "a2"),
					gjob(t, 5, ticket.Ready, "h5")}
			},
			of:     map[int]string{1: "a", 2: "a"},
			weight: even,
			want:   nil,
			wait:   map[int]WaitKind{5: WaitMaxWorkers},
		},
		{
			name: "a held goal's ready jobs wait and its share is borrowed",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 1, ticket.Ready, "a1"), gjob(t, 2, ticket.Ready, "h2"), gjob(t, 3, ticket.Ready, "h3")}
			},
			of:     map[int]string{1: "a"},
			weight: even,
			held:   map[string]string{"a": "budget spent: $201 of $200"},
			want:   []int{2, 3},
			wait:   map[int]WaitKind{1: WaitGoal},
		},
		{
			name: "a ready job held by overlap is owed nothing, so its slot is borrowed",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				// 4 (ad hoc) overlaps a's running 1; a's 3 borrows ad hoc's idle slot.
				return []*job.Job{gjob(t, 1, ticket.InProgress, "src/**"), gjob(t, 3, ticket.Ready, "a3"),
					gjob(t, 4, ticket.Ready, "src/x.go")}
			},
			of:     map[int]string{1: "a", 3: "a"},
			weight: even,
			want:   []int{3},
			wait:   map[int]WaitKind{4: WaitOverlap},
		},
		{
			name: "weights 3:1 of four slots",
			max:  4,
			jobs: func(t *testing.T) []*job.Job {
				var fs []*job.Job
				for i := 1; i <= 6; i++ {
					fs = append(fs, gjob(t, i, ticket.Ready, fmt.Sprintf("p%d", i)))
				}
				return fs
			},
			// 1, 2 ad hoc; 3..6 goal a.
			of:     map[int]string{3: "a", 4: "a", 5: "a", 6: "a"},
			weight: map[string]int{"a": 3, goal.AdHoc: 1},
			want:   []int{1, 3, 4, 5},
			// Once every slot is taken max_workers is the wait, as without goals.
			wait: map[int]WaitKind{2: WaitShare, 6: WaitMaxWorkers},
		},
		{
			name: "paused: within a share the wait is paused, past it the share",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 1, ticket.Ready, "a1"), gjob(t, 2, ticket.Ready, "a2"), gjob(t, 3, ticket.Ready, "h3")}
			},
			of:     map[int]string{1: "a", 2: "a"},
			weight: even,
			paused: true,
			want:   nil,
			wait:   map[int]WaitKind{1: WaitPaused, 2: WaitPaused, 3: WaitPaused},
		},
		{
			name: "a goal whose share rounds to 0 runs only on borrowed slots",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 1, ticket.InProgress, "h1"), gjob(t, 2, ticket.Ready, "h2"), gjob(t, 3, ticket.Ready, "c3")}
			},
			// Ad hoc's 2 borrows a's idle share (a has nothing ready); then max_workers holds c's 3.
			of:     map[int]string{3: "c"},
			weight: map[string]int{"a": 1, "c": 1, goal.AdHoc: 1},
			want:   []int{2},
			wait:   map[int]WaitKind{3: WaitMaxWorkers},
		},
		{
			name: "a zero share borrows an idle slot no one is owed",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 3, ticket.Ready, "c3")}
			},
			of:     map[int]string{3: "c"},
			weight: map[string]int{"a": 1, "c": 1, goal.AdHoc: 1},
			want:   []int{3},
			wait:   map[int]WaitKind{},
		},
		{
			name: "an in-progress job of a held goal keeps running",
			max:  2,
			jobs: func(t *testing.T) []*job.Job {
				return []*job.Job{gjob(t, 1, ticket.InProgress, "a1"), gjob(t, 2, ticket.Ready, "a2")}
			},
			of:     map[int]string{1: "a", 2: "a"},
			weight: even,
			held:   map[string]string{"a": "paused"},
			want:   nil,
			wait:   map[int]WaitKind{2: WaitGoal},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := goals(fstate(tc.max, tc.jobs(t)...), tc.of, tc.weight, tc.held)
			s.Paused = tc.paused
			d := Decide(s)
			if got := shareDispatched(d); !slices.Equal(got, tc.want) {
				t.Errorf("dispatched %v, want %v (waiting %v)", got, tc.want, d.Waiting)
			}
			if got := shareWaits(d); !maps.Equal(got, tc.wait) {
				t.Errorf("waits %v, want %v (%v)", got, tc.wait, d.Waiting)
			}
		})
	}
}

func TestShareReasons(t *testing.T) {
	// Shares of two among a, b, c and ad hoc, all weight 1: ad hoc 1, a 1, b and c 0.
	s := goals(fstate(2, gjob(t, 1, ticket.Ready, "c1"), gjob(t, 2, ticket.Ready, "a2"), gjob(t, 3, ticket.Ready, "h3"),
		gjob(t, 4, ticket.Ready, "b4"), gjob(t, 5, ticket.Ready, "a5")),
		map[int]string{1: "c", 2: "a", 4: "b", 5: "a"}, map[string]int{"a": 1, "b": 1, "c": 1, goal.AdHoc: 1},
		map[string]string{"b": "budget"})
	d := Decide(s)
	var got []string
	for _, w := range d.Waiting {
		got = append(got, string(w.Kind)+" ["+w.Goal+"] "+w.String())
	}
	want := []string{
		"share [c] 00001 goal c has no share of its own (0 of 2 workers): it runs only on borrowed slots; 2 free slots owed to other goals",
		"goal [b] 00004 goal b held: budget",
		"max-workers [] 00005 max_workers (2) reached",
	}
	if !slices.Equal(got, want) {
		t.Errorf("waits:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := shareDispatched(d); !slices.Equal(got, []int{2, 3}) {
		t.Errorf("dispatched %v, want [2 3]", got)
	}
	if r := ShareReason("port", 2, 4, 1); r != "goal port at its share (2 of 4 workers); 1 free slot owed to other goals" {
		t.Errorf("ShareReason = %q", r)
	}
	if r := ShareReason(goal.AdHoc, 1, 3, 2); r != "ad-hoc jobs at their share (1 of 3 workers); 2 free slots owed to other goals" {
		t.Errorf("ShareReason ad hoc = %q", r)
	}
}

func TestGoalFacts(t *testing.T) {
	gl := func(slug string, s goal.Status, hold goal.Hold, w int) *goal.Goal {
		return &goal.Goal{Slug: slug, Status: s, Hold: hold, Weight: w}
	}
	jobs := []*job.Job{
		touching(t, 1, ticket.Ready, "goal: a", "a1"),
		touching(t, 2, ticket.Ready, "goal: d", "d2"),
		touching(t, 3, ticket.Ready, "goal: h", "h3"),
		touching(t, 4, ticket.Ready, "", "x4"),
	}
	if g := goalFacts([]*goal.Goal{gl("d", goal.Draft, "", 1)}, nil, jobs, 1); g.On {
		t.Errorf("goalFacts with only a draft goal = %+v, want off", g)
	}
	g := goalFacts([]*goal.Goal{gl("a", goal.Active, "", 3), gl("d", goal.Draft, "", 1), gl("h", goal.Held, goal.HoldBudget, 0)}, nil, jobs, 2)
	if !g.On || !maps.Equal(g.Weight, map[string]int{"a": 3, "h": 1, goal.AdHoc: 2}) {
		t.Errorf("goalFacts = %+v", g)
	}
	// A draft goal's job counts as ad hoc.
	if want := map[ticket.ID]string{fid(1): "a", fid(3): "h"}; !maps.Equal(g.Of, want) {
		t.Errorf("Of = %v, want %v", g.Of, want)
	}
	if !maps.Equal(g.Held, map[string]string{"h": "budget"}) {
		t.Errorf("Held = %v", g.Held)
	}
}

// A held goal's in-progress job whose worker died starts no worker: its replacement waits as
// WaitGoal (a bricked one: TestHeldGoalBrickedNotReplaced). A job past its redispatches still fails.
func TestHeldGoalWorkerNotReplaced(t *testing.T) {
	s := fstate(3, touching(t, 1, ticket.InProgress, "worker: w1", "a1"), touching(t, 2, ticket.InProgress, "worker: w2", "a2"),
		touching(t, 3, ticket.InProgress, "worker: w3", "h3"))
	s.Goals = GoalFacts{On: true, Of: map[ticket.ID]string{fid(1): "a", fid(2): "a"}, Weight: map[string]int{"a": 1, goal.AdHoc: 1},
		Held: map[string]string{"a": "paused"}}
	s.Redispatches = map[ticket.ID]int{fid(2): MaxRedispatches}
	d := Decide(s)
	var acts []string
	for _, a := range d.Actions {
		acts = append(acts, string(a.Kind)+" "+a.ID.String())
	}
	if want := []string{"fail 00002", "redispatch 00003"}; !slices.Equal(acts, want) {
		t.Errorf("actions = %q, want %q", acts, want)
	}
	if len(d.Waiting) != 1 || d.Waiting[0].Kind != WaitGoal || d.Waiting[0].Goal != "a" ||
		d.Waiting[0].Reason != "goal a held: paused; worker w1 is gone" {
		t.Errorf("waiting = %+v", d.Waiting)
	}

	// Without the hold it is redispatched.
	s.Goals.Held = nil
	if got := Plan(s); len(got) == 0 || got[0].Kind != Redispatch || got[0].ID != fid(1) {
		t.Errorf("after the hold: %v", got)
	}
}

// A goal whose goal.md can't be read counts as held: its jobs start no worker.
func TestGoalFactsUnreadable(t *testing.T) {
	jobs := []*job.Job{touching(t, 1, ticket.Ready, "goal: bad", "b1"), touching(t, 2, ticket.Ready, "", "x2")}
	problems := []ticket.Problem{{Path: "/data/goals/bad/goal.md", Err: errors.New("yaml: bad\nmore")}}
	g := goalFacts(nil, problems, jobs, 1)
	if !g.On || g.Of[fid(1)] != "bad" || g.Held["bad"] != "goal.md unreadable: yaml: bad" {
		t.Fatalf("goalFacts = %+v", g)
	}
	d := Decide(goals(fstate(2, jobs...), map[int]string{1: "bad"}, g.Weight, g.Held))
	if got := shareDispatched(d); !slices.Equal(got, []int{2}) {
		t.Errorf("dispatched %v, want [2]", got)
	}
	if w := shareWaits(d); w[1] != WaitGoal {
		t.Errorf("waits %v", w)
	}
}

// An under-share goal's job that is backing off is owed nothing, so another goal borrows its slot.
func TestShareDemandSkipsBackoff(t *testing.T) {
	s := goals(fstate(2, gjob(t, 1, ticket.Ready, "a1"), gjob(t, 2, ticket.Ready, "a2"), gjob(t, 3, ticket.Ready, "h3")),
		map[int]string{1: "a", 2: "a"}, map[string]int{"a": 1, goal.AdHoc: 1}, nil)
	s.Backoff = map[ticket.ID]time.Time{fid(3): now.Add(time.Minute)}
	d := Decide(s)
	if got := shareDispatched(d); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("dispatched %v, want [1 2] (waiting %v)", got, d.Waiting)
	}
}

// A held goal's worker bricked by the usage limit isn't replaced.
func TestHeldGoalBrickedNotReplaced(t *testing.T) {
	s := fstate(9, ft(t, 2, ticket.InProgress, `worker: "w2"`))
	s.Terminals = []hc.Terminal{jobWorker("w2", 2, true)}
	s.Limit = limit.State{Resumed: []limit.Agent{{Terminal: "w2", Role: hc.RoleWorker, Job: "00002", Session: "s2", Watch: limit.WatchBricked}}}
	s.Goals = GoalFacts{On: true, Of: map[ticket.ID]string{fid(2): "a"}, Weight: map[string]int{"a": 1, goal.AdHoc: 1},
		Held: map[string]string{"a": "budget"}}
	d := Decide(s)
	if len(d.Actions) != 0 || len(d.Waiting) != 1 || d.Waiting[0].Kind != WaitGoal ||
		d.Waiting[0].Reason != "goal a held: budget; worker w2 bricked by the usage limit" {
		t.Errorf("decision = %+v", d)
	}
}
