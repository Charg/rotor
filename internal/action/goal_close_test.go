package action

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func writeGoal(t *testing.T, data, slug, fm string) {
	t.Helper()
	testutil.WriteFile(t, data, "goals/"+slug+"/goal.md", "---\n"+fm+"done_when: \"it works\"\n---\n# "+slug+"\n")
}

func goalNow(t *testing.T, data, slug string) goal.Status {
	t.Helper()
	g, err := goal.Load(data, slug)
	if err != nil {
		t.Fatal(err)
	}
	return g.Status
}

func TestDoneGoal(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "confirmed", "status: active\n")
	writeGoal(t, data, "closed", "status: active\ndone: director\n")
	writeGoal(t, data, "measured", "status: active\ndone: director\nmeasure:\n  command: just measure\n")
	// A person (or a worker) can't declare a goal done: that is the director's call.
	for _, actor := range []ticket.Actor{ticket.Human, ticket.Worker, ticket.Rotor} {
		if _, err := DoneGoal(data, actor, "confirmed", ""); err == nil || !strings.Contains(err.Error(), "is for director, not "+string(actor)) {
			t.Errorf("done by %s: %v", actor, err)
		}
	}
	ev, err := DoneGoal(data, ticket.Director, "confirmed", "all ported")
	if err != nil || ev.To != "confirm" || ev.Detail != "all ported" || ev.Actor != "director" {
		t.Errorf("done with done = confirm: %+v, %v", ev, err)
	}
	if ev, err := DoneGoal(data, ticket.Director, "closed", ""); err != nil || ev.To != "done" {
		t.Errorf("done with done = director: %+v, %v", ev, err)
	}
	// With a measure, the last point must meet done_when ("it works" isn't an expression, and
	// there's no point anyway).
	if _, err := DoneGoal(data, ticket.Director, "measured", ""); err == nil || !strings.Contains(err.Error(), "no measure point yet") {
		t.Errorf("done without a measure point: %v", err)
	}
	if goalNow(t, data, "measured") != goal.Active {
		t.Error("refused done moved the goal")
	}
}

func TestAcceptAndReopenGoal(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "a", "status: confirm\n")
	writeGoal(t, data, "b", "status: confirm\n")
	writeGoal(t, data, "c", "status: active\n")
	if ev, err := AcceptGoal(data, ticket.Human, "a"); err != nil || ev.From != "confirm" || ev.To != "done" {
		t.Errorf("accept = %+v, %v", ev, err)
	}
	if _, err := AcceptGoal(data, ticket.Director, "b"); err == nil {
		t.Error("the director accepted its own goal")
	}
	if _, err := AcceptGoal(data, ticket.Human, "c"); err == nil || !strings.Contains(err.Error(), "is active, not confirm") {
		t.Errorf("accept of an active goal: %v", err)
	}
	if _, err := ReopenGoal(data, ticket.Human, "b", "  "); err == nil || !strings.Contains(err.Error(), "--note") {
		t.Errorf("reopen without a note: %v", err)
	}
	ev, err := ReopenGoal(data, ticket.Human, "b", "the CLI isn't ported")
	if err != nil || ev.From != "confirm" || ev.To != "active" || ev.Detail != "note: the CLI isn't ported" {
		t.Fatalf("reopen = %+v, %v", ev, err)
	}
	b, _ := os.ReadFile(filepath.Join(goal.Dir(data, "b"), goal.SteeringFile))
	if !strings.Contains(string(b), "## n1 ") || !strings.Contains(string(b), "the CLI isn't ported") {
		t.Errorf("steering.md:\n%s", b)
	}
	if _, err := ReopenGoal(data, ticket.Human, "c", "x"); err == nil {
		t.Error("reopened an active goal")
	}
}

// Abandoning a goal parks its never-dispatched ready job, fails the ready job dispatched before
// (a retry) with the detail, and leaves its in-progress and draft jobs and other goals' jobs alone.
func TestAbandonGoal(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "parser", "status: active\n")
	writeGoal(t, data, "other", "status: active\n")
	testutil.WriteFile(t, data, "jobs/fresh-00001/spec.md", "---\nstatus: ready\ngoal: parser\n---\n# Fresh\n")
	testutil.WriteFile(t, data, "jobs/fresh-00001/issues/01-x.md", "---\ntitle: X\nstatus: ready\n---\n")
	testutil.WriteFile(t, data, "jobs/retried-00002/spec.md", "---\nstatus: ready\ngoal: parser\nbranch: \"rotor/00002\"\n---\n# Retried\n")
	testutil.WriteFile(t, data, "jobs/running-00003/spec.md", "---\nstatus: in-progress\ngoal: parser\n---\n# Running\n")
	testutil.WriteFile(t, data, "jobs/drafted-00004/spec.md", "---\nstatus: draft\ngoal: parser\n---\n# Draft\n")
	testutil.WriteFile(t, data, "jobs/theirs-00005/spec.md", "---\nstatus: ready\ngoal: other\n---\n# Theirs\n")
	for _, e := range []events.Event{
		{Ticket: "00002", From: "ready", To: "in-progress"},
		{Ticket: "00002", From: "in-progress", To: "failed"},
		{Ticket: "00002", From: "failed", To: "ready"},
		{Ticket: "00003", From: "ready", To: "in-progress"},
	} {
		if err := events.Append(data, e); err != nil {
			t.Fatal(err)
		}
	}
	res, err := AbandonGoal(data, ticket.Human, "parser")
	if err != nil {
		t.Fatal(err)
	}
	if res.Event.Ticket != "goal:parser" || res.Event.To != "abandoned" ||
		strings.Join(res.Parked, ",") != "00001" || strings.Join(res.Failed, ",") != "00002" || len(res.Skipped) != 0 {
		t.Errorf("result = %+v", res)
	}
	if want := "goal:parser: active → abandoned; parked 00001; failed 00002 (goal abandoned)"; res.String() != want {
		t.Errorf("String() = %q, want %q", res.String(), want)
	}
	if goalNow(t, data, "parser") != goal.Abandoned || goalNow(t, data, "other") != goal.Active {
		t.Error("goal statuses wrong")
	}
	store, err := job.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	for serial, want := range map[int]ticket.Status{1: ticket.Draft, 2: ticket.Failed, 3: ticket.InProgress, 4: ticket.Draft, 5: ticket.Ready} {
		if got := store.Get(serial).Status; got != want {
			t.Errorf("job %05d = %s, want %s", serial, got, want)
		}
	}
	if tk := store.Get(1).Tickets[0]; tk.Status != ticket.Draft {
		t.Errorf("parked job's ticket = %s, want draft", tk.Status)
	}
	if store.Get(2).Branch != "rotor/00002" {
		t.Error("the failed job lost its branch")
	}
	evs, _ := events.Read(data)
	var failed events.Event
	for _, e := range evs {
		if e.Ticket == "00002" && e.To == "failed" && e.From == "ready" {
			failed = e
		}
	}
	if failed.Detail != AbandonDetail || failed.Actor != "human" {
		t.Errorf("failure event = %+v", failed)
	}
	// Abandoned is final.
	if _, err := AbandonGoal(data, ticket.Human, "parser"); err == nil {
		t.Error("abandoned an abandoned goal")
	}
	if _, err := AbandonGoal(data, ticket.Director, "other"); err == nil {
		t.Error("the director abandoned a goal")
	}
}
