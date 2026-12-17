package events_test

import (
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// Lines written before goal and tick existed still parse, with both empty; events without them
// are written without the keys.
func TestOldLinesParse(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, events.File,
		"{\"ts\":\"2026-01-02T03:04:05Z\",\"ticket\":\"00001\",\"from\":\"ready\",\"to\":\"in-progress\",\"actor\":\"rotor\",\"detail\":\"\"}\n")
	if err := events.Append(root, events.Event{Ticket: "00002", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	evs, err := events.Read(root)
	if err != nil || len(evs) != 2 || evs[0].Goal != "" || evs[0].Tick != 0 || evs[0].To != "in-progress" {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	b, _ := os.ReadFile(events.Path(root))
	if strings.Contains(string(b), "\"goal\"") || strings.Contains(string(b), "\"tick\"") {
		t.Errorf("events without a goal wrote the keys:\n%s", b)
	}
}

// SetSource stamps every event that names no goal until it is cleared; an event's own goal wins.
func TestSetSource(t *testing.T) {
	root := t.TempDir()
	events.SetSource(events.Source{Goal: "port", Tick: 3})
	t.Cleanup(func() { events.SetSource(events.Source{}) })
	for _, e := range []events.Event{{Ticket: "00001"}, {Ticket: "00002", Goal: "docs", Tick: 9}} {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	events.SetSource(events.Source{})
	if err := events.Append(root, events.Event{Ticket: "00003"}); err != nil {
		t.Fatal(err)
	}
	evs, _ := events.Read(root)
	want := []events.Source{{Goal: "port", Tick: 3}, {Goal: "docs", Tick: 9}, {}}
	for i, e := range evs {
		if (events.Source{Goal: e.Goal, Tick: e.Tick}) != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, e, want[i])
		}
	}
}

// job.Request and ticket.Request carry a goal and tick onto their events.
func TestRequestsCarryGoalAndTick(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, "jobs/four-00004/spec.md", "---\nstatus: draft\n---\n# Four\n")
	testutil.WriteFile(t, root, "jobs/four-00004/issues/01-a.md", "---\ntitle: A\nstatus: draft\n---\n")
	_, tev, err := ticket.Transition(root, ticket.Request{ID: ticket.ID{Job: 4, Number: 1}, To: ticket.Ready, Actor: ticket.Director, Goal: "port", Tick: 2})
	if err != nil {
		t.Fatal(err)
	}
	_, jev, err := job.Transition(root, job.Request{Serial: 4, To: ticket.Ready, Actor: ticket.Director, Goal: "port", Tick: 2})
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := events.Read(root)
	for i, e := range append(evs, tev, jev) {
		if e.Goal != "port" || e.Tick != 2 {
			t.Errorf("event %d = %+v, want goal port, tick 2", i, e)
		}
	}
}
