package main

import (
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/role"
)

// Every event a director's tick causes (a job's creation and transition, its tickets', a concern)
// carries its goal and tick; a person's carry neither.
func TestDirectorEventsCarryGoalAndTick(t *testing.T) {
	for _, director := range []bool{true, false} {
		t.Run(map[bool]string{true: "director", false: "person"}[director], func(t *testing.T) {
			directorEvents(t, director)
		})
	}
	// The stamp ends with the command that set it.
	t.Setenv(role.Env, "")
	repo, _ := project(t)
	if _, _, err := run(t, "-C", repo, "job", "ls"); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	if err := events.Append(data, events.Event{Ticket: "00001"}); err != nil {
		t.Fatal(err)
	}
	if evs, _ := events.Read(data); evs[0].Goal != "" || evs[0].Tick != 0 {
		t.Errorf("a person's command left the director's stamp: %+v", evs[0])
	}
}

func directorEvents(t *testing.T, director bool) {
	repo, wt := workProject(t)
	noCore(t)
	data := dataDir(t, repo)
	if _, err := goal.Create(data, "port", ""); err != nil {
		t.Fatal(err)
	}
	if director {
		t.Setenv(role.Env, role.Director)
		t.Setenv(role.GoalEnv, "port")
		t.Setenv(role.TickEnv, "5")
	} else {
		t.Setenv(role.Env, "")
	}
	before, _ := events.Read(data)
	out, _, err := run(t, "-C", wt, "job", "new", "--kind", "spike", "--slug", "probe")
	if err != nil {
		t.Fatal(err)
	}
	serial := out[:5]
	for _, args := range [][]string{{"job", "ready", serial}, {"concern", "Flaky lock test"}} {
		if _, _, err := run(t, append([]string{"-C", wt}, args...)...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	evs, err := events.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	evs = evs[len(before):]
	if len(evs) < 3 {
		t.Fatalf("director=%v: events = %+v, want the creation, the ready and the concern", director, evs)
	}
	for _, e := range evs {
		if director && (e.Goal != "port" || e.Tick != 5 || e.Actor != "director") {
			t.Errorf("director's event %+v: want goal port, tick 5, actor director", e)
		}
		if !director && (e.Goal != "" || e.Tick != 0) {
			t.Errorf("person's event %+v names a goal or tick", e)
		}
	}
}

// A director whose goal or tick is missing is refused before it can log anything unattributed.
func TestDirectorWithoutTickRefused(t *testing.T) {
	repo, _ := project(t)
	t.Setenv(role.Env, role.Director)
	t.Setenv(role.GoalEnv, "port")
	t.Setenv(role.TickEnv, "")
	if _, _, err := run(t, "-C", repo, "job", "ls"); err == nil {
		t.Error("a director with no tick ran a command")
	}
}
