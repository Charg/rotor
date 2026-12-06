package review

import (
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// A stay recorded before the rename names the stage review: it counts as a stay in merging, and
// a review → merging entry (never written, but the same stage) starts no new one.
func TestMergingRoundCountsLegacyReview(t *testing.T) {
	root := t.TempDir()
	id := ticket.JobID(1)
	for _, e := range []events.Event{
		{From: "grading", To: "review"},
		{From: "review", To: "review"},
		{From: "review", To: "in-progress"},
		{From: "grading", To: "merging"},
		{From: "review", To: "merging"},
	} {
		e.Ticket, e.Actor = id.String(), "rotor"
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := mergingRound(root, id); err != nil || n != 2 {
		t.Fatalf("mergingRound = %d, %v, want 2", n, err)
	}
}
