package merge

import (
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// review is the code review stage before merging: entering it starts no stay in merging, and
// review → merging does.
func TestMergingRoundCountsFromReview(t *testing.T) {
	root := t.TempDir()
	id := ticket.JobID(1)
	for _, e := range []events.Event{
		{From: "grading", To: "review"},
		{From: "review", To: "merging"},
		{From: "merging", To: "merging"},
		{From: "merging", To: "in-progress"},
		{From: "grading", To: "review"},
		{From: "review", To: "in-progress"},
		{From: "grading", To: "merging"},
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
