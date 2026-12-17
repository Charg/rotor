package reconcile

import (
	"context"
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/ticket"
)

// readyJob is a ready job of one ticket touching touches.
func readyJob(t *testing.T, serial int, touches string) *job.Job {
	return ft(t, serial, ticket.Ready, "", ftk(t, serial, 1, ticket.Ready, "touches: ["+touches+"]"))
}

// waits returns d's waits of kind k by job.
func waits(d Decision, k WaitKind) []Wait {
	var out []Wait
	for _, w := range d.Waiting {
		if w.Kind == k {
			out = append(out, w)
		}
	}
	return out
}

func dispatched(d Decision) []ticket.ID {
	var out []ticket.ID
	for _, a := range d.Actions {
		if a.Kind == Dispatch {
			out = append(out, a.ID)
		}
	}
	return out
}

// No free slot holds a dispatch as WaitSlots; a freed slot lets it through, and a job whose
// worktree already holds one needs none.
func TestPlanWaitSlots(t *testing.T) {
	for _, tc := range []struct {
		name  string
		slots SlotFacts
		want  []ticket.ID
		held  []ticket.ID
	}{
		{"none free", SlotFacts{On: true, Range: "1..2"}, nil, []ticket.ID{fid(1), fid(2), fid(3)}},
		{"two free, one kept for review", SlotFacts{On: true, Range: "1..2", Free: 2}, []ticket.ID{fid(1)}, []ticket.ID{fid(2), fid(3)}},
		{"held needs none", SlotFacts{On: true, Range: "1..2", Free: 2, Held: map[ticket.ID]bool{fid(1): true}},
			[]ticket.ID{fid(1), fid(2)}, []ticket.ID{fid(3)}},
		{"no slots", SlotFacts{}, []ticket.ID{fid(1), fid(2), fid(3)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fstate(5, readyJob(t, 1, `"a"`), readyJob(t, 2, `"b"`), readyJob(t, 3, `"c"`))
			s.Slots = tc.slots
			d := Decide(s)
			if got := dispatched(d); !slices.Equal(got, tc.want) {
				t.Errorf("dispatched %v, want %v", got, tc.want)
			}
			var held []ticket.ID
			for _, w := range waits(d, WaitSlots) {
				held = append(held, w.ID)
				if w.Reason != "no free slot in 1..2" && w.Reason != "the last free slot in 1..2 is kept for code review" {
					t.Errorf("reason = %q", w.Reason)
				}
			}
			if !slices.Equal(held, tc.held) {
				t.Errorf("held %v, want %v", held, tc.held)
			}
		})
	}
}

// slotFacts counts free slots past records and the busy probe, up to the ready jobs that need
// one, and marks a job whose worktree holds a slot.
func TestSlotFacts(t *testing.T) {
	s := fstate(5, readyJob(t, 1, `"a"`), readyJob(t, 2, `"b"`), readyJob(t, 3, `"c"`))
	s.Config.Data = t.TempDir()
	s.Config.Slots = config.Slots{Min: 1, Max: 5}
	wt := dispatch.JobPlanFor(s.Config, s.Jobs[0]).Worktree
	if err := slot.Claim(s.Config.Data, slot.Record{Slot: 1, Worktree: wt, Job: "00001"}); err != nil {
		t.Fatal(err)
	}
	var probed []int
	busy := func(_ context.Context, n int) (bool, error) {
		probed = append(probed, n)
		return n == 2, nil
	}
	sf, err := slotFacts(t.Context(), s.Config, s.Jobs, busy, true)
	if err != nil {
		t.Fatal(err)
	}
	if !sf.On || sf.Range != "1..5" || sf.Free != 3 || !sf.Held[fid(1)] || sf.Held[fid(2)] {
		t.Errorf("facts = %+v", sf)
	}
	if !slices.Equal(probed, []int{2, 3, 4, 5}) {
		t.Errorf("probed %v, want [2 3 4 5]: stop at the two jobs that need one and one for review", probed)
	}
	probed = nil
	if sf, err := slotFacts(t.Context(), s.Config, s.Jobs, busy, false); err != nil || len(probed) != 0 || sf.Free != 3 {
		t.Errorf("without a probe: %+v, %v, probed %v", sf, err, probed)
	}
	s.Config.Slots = config.Slots{}
	if sf, err := slotFacts(t.Context(), s.Config, s.Jobs, busy, true); err != nil || sf.On {
		t.Errorf("without [slots]: %+v, %v", sf, err)
	}
}

// A job that won't be reviewed (a spike, or review off) needs no slot kept for review.
func TestPlanSlotsUnreviewed(t *testing.T) {
	s := fstate(5, ft(t, 1, ticket.Ready, "kind: spike"), readyJob(t, 2, `"b"`))
	s.Slots = SlotFacts{On: true, Range: "1..1", Free: 1}
	d := Decide(s)
	if got := dispatched(d); !slices.Equal(got, []ticket.ID{fid(1)}) {
		t.Errorf("dispatched %v, want the spike", got)
	}
	s = fstate(5, readyJob(t, 2, `"b"`))
	s.Config.Review.Enabled = false
	s.Slots = SlotFacts{On: true, Range: "1..1", Free: 1}
	if got := dispatched(Decide(s)); !slices.Equal(got, []ticket.ID{fid(2)}) {
		t.Errorf("review off: dispatched %v", got)
	}
}
