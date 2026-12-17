package reconcile

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ticket"
)

// heldState is TestDecidePaused's state, under the account hold s instead of a pause: a ready
// job, a dead worker, a done job, a merging job, a grading job whose grader hasn't started, one
// whose grader has, a chore graded by verify alone, and a job in review with no reviewer yet.
func heldState(t *testing.T, hold limit.State) State {
	s := fstate(9,
		ft(t, 1, ticket.Ready, ""),
		ft(t, 2, ticket.InProgress, `worker: "w2"`),
		ft(t, 3, ticket.Done, ""),
		ft(t, 4, ticket.Merging, ""),
		ft(t, 5, ticket.Grading, "", ftk(t, 5, 1, ticket.Done)),
		ft(t, 6, ticket.Grading, "", ftk(t, 6, 1, ticket.Done)),
		ft(t, 7, ticket.Grading, "kind: chore"),
		ft(t, 8, ticket.Review, ""),
	)
	s.Limit, s.Grading, s.Merging, s.Reviewing = hold, true, true, true
	s.Config.WorktreeRoot, s.Worktrees = "/repo-wt", []string{"/repo-wt/00003"}
	s.Terminals = []hc.Terminal{jobWorker("w2", 2, false), jobGrader("g6", 6, 1, "idle")}
	s.GraderStarted = map[ticket.ID]bool{{Job: 6, Number: 1}: true}
	s.Graded = map[ticket.ID]bool{fid(6): true}
	return s
}

// Under the account hold, Decide starts no agent: dispatch, redispatch, a grading step that would
// start a grader and a review step that would start a reviewer wait as limited, with the lift time
// in the reason. Merge watching, reaping, collecting a started grader and a verify-only grade go on.
// Past the lift time they run again.
func TestDecideLimited(t *testing.T) {
	lifts := now.Add(30 * time.Minute)
	s := heldState(t, limit.State{Kind: cost.RefusalLimit, RateLimitType: "five_hour", Seen: now.Add(-30 * time.Minute), Lifts: lifts})

	d := Decide(s)
	if got, want := render(d.Actions), []string{"reap 00003", "watch-merge 00004", "grade 00006", "grade 00007"}; !slices.Equal(got, want) {
		t.Errorf("actions = %q, want %q", got, want)
	}
	var limited []string
	for _, w := range d.Waiting {
		if w.Kind != WaitLimited {
			t.Errorf("wait %q is %s, want %s", w, w.Kind, WaitLimited)
			continue
		}
		if !w.Until.Equal(lifts) {
			t.Errorf("wait %q until %v, want %v", w, w.Until, lifts)
		}
		if want := "lifts at " + lifts.Local().Format("2006-01-02 15:04"); !strings.Contains(w.Reason, want) {
			t.Errorf("wait %q, want %q in its reason", w, want)
		}
		limited = append(limited, strings.SplitN(w.String(), ";", 2)[0])
	}
	want := []string{
		"00005 limited: grade would start a grader",
		"00008 limited: review would start a reviewer or the judge",
		"00002 limited: redispatch would start a worker",
		"00001 limited: dispatch would start a worker",
	}
	if !slices.Equal(limited, want) {
		t.Errorf("limited waits = %q, want %q", limited, want)
	}

	// Past its lift time the hold holds nothing.
	s.Now = lifts.Add(time.Second)
	got := render(Plan(s))
	for _, a := range []string{"dispatch 00001", "redispatch 00002", "grade 00005", "review 00008"} {
		if !slices.Contains(got, a) {
			t.Errorf("past the lift time, actions = %q, want %q", got, a)
		}
	}
}

// An auth hold has no lift time: it holds until rotor resume clears it.
func TestDecideLimitedAuth(t *testing.T) {
	s := heldState(t, limit.State{Kind: cost.RefusalAuth, Seen: now})
	s.Now = now.Add(1000 * time.Hour)
	d := Decide(s)
	if len(d.Waiting) != 4 {
		t.Fatalf("waiting = %q", d.Waiting)
	}
	for _, w := range d.Waiting {
		if w.Kind != WaitLimited || !w.Until.IsZero() || !strings.Contains(w.Reason, "expired login, until rotor resume") {
			t.Errorf("wait = %+v", w)
		}
	}
	// A pause shows as the pause.
	s.Paused = true
	for _, w := range Decide(s).Waiting {
		if w.Kind != WaitPaused {
			t.Errorf("paused and held: wait = %+v", w)
		}
	}
}

// A worker the hold left bricked is replaced, unless the hold or a pause holds the replacement.
func TestDecideReplaceHeld(t *testing.T) {
	bricked := limit.Agent{Terminal: "w2", Role: hc.RoleWorker, Job: "00002", Session: "s2", Turn: 3, Watch: limit.WatchBricked}
	state := func() State {
		s := fstate(9, ft(t, 2, ticket.InProgress, `worker: "w2"`))
		s.Terminals = []hc.Terminal{jobWorker("w2", 2, true)}
		s.Limit = limit.State{Resumed: []limit.Agent{bricked}}
		return s
	}
	d := Decide(state())
	if got := render(d.Actions); !slices.Equal(got, []string{"replace 00002"}) || d.Actions[0].Replaces != "w2" ||
		d.Actions[0].Reason != "bricked by the usage limit: worker w2 (session s2)" {
		t.Fatalf("actions = %q (%+v)", got, d.Actions)
	}
	s := state()
	s.Limit.Kind, s.Limit.Seen, s.Limit.Lifts = cost.RefusalLimit, now, now.Add(time.Hour)
	if d := Decide(s); len(d.Actions) != 0 || len(d.Waiting) != 1 || d.Waiting[0].Kind != WaitLimited ||
		!strings.HasPrefix(d.Waiting[0].Reason, "limited: replace would start a worker") {
		t.Errorf("limited: %+v", d)
	}
	s = state()
	s.Paused = true
	if d := Decide(s); len(d.Actions) != 0 || len(d.Waiting) != 1 || d.Waiting[0].Kind != WaitPaused {
		t.Errorf("paused: %+v", d)
	}
}
