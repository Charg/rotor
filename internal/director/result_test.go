package director_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
)

func TestParseResult(t *testing.T) {
	logged := []director.Logged{{Command: "job new", Job: "00120"}, {Command: "job ready", Job: "00120"}}
	ok := `{"summary":"split the parser job","phase":"parser","notes":[{"id":"n3","response":"kept tests first"}],
"actions":[{"command":"job new","job":"00120","reason":"split 00117"},{"command":"job ready","job":"00120","reason":"queue low"},
{"command":"goal status","reason":"look"}]}`
	for _, tc := range []struct {
		name, data string
		notes      []string
		logged     []director.Logged
		problem    string
		unreported int
	}{
		{"usable", ok, []string{"n3"}, logged, "", 0},
		{"empty", "", nil, nil, "no result written", 0},
		{"not json", "{", nil, nil, "not JSON", 0},
		{"no summary", `{"idle":"x"}`, nil, nil, "no summary", 0},
		{"note unacknowledged", ok, []string{"n3", "n4"}, logged, "n4 is not acknowledged", 0},
		{"claimed but not logged", ok, []string{"n3"}, logged[:1], "not in the event log", 0},
		{"logged but not listed", ok, []string{"n3"}, append(logged, director.Logged{Command: "concern"}), "", 1},
		{"nothing done, no reason", `{"summary":"s"}`, nil, nil, "no idle reason", 0},
		{"idle", `{"summary":"s","idle":"a job is still grading"}`, nil, nil, "", 0},
		{"action without reason", `{"summary":"s","actions":[{"command":"job new","job":"00120"}]}`, nil, logged, "has no reason", 0},
		{"a concern names no job", `{"summary":"s","actions":[{"command":"concern","job":"00099","reason":"r"}]}`, nil,
			[]director.Logged{{Command: "concern"}}, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, c, problem := director.ParseResult([]byte(tc.data), tc.notes, tc.logged)
			if (tc.problem == "") != (problem == "") || !strings.Contains(problem, tc.problem) {
				t.Errorf("problem = %q, want %q", problem, tc.problem)
			}
			if len(c.Unreported) != tc.unreported {
				t.Errorf("unreported = %v, want %d", c.Unreported, tc.unreported)
			}
		})
	}
}

// LoggedOf reads a tick's commands back from the events stamped with its goal and tick.
func TestLoggedOf(t *testing.T) {
	src := func(e events.Event) events.Event { e.Goal, e.Tick = "port", 2; return e }
	evs := []events.Event{
		src(events.Event{Ticket: "00120", To: "draft", Detail: "created (feature)"}),
		src(events.Event{Ticket: "00120", From: "draft", To: "ready"}),
		src(events.Event{Ticket: "00120/01", From: "draft", To: "ready", Detail: "readied with job 00120"}),
		src(events.Event{Ticket: "00110", From: "failed", To: "ready"}),
		src(events.Event{Ticket: "00111", From: "failed", To: "superseded", Detail: "superseded by 00120"}),
		src(events.Event{Ticket: "00001/04", To: "draft", Detail: "concern raised by director"}),
		src(events.Event{Ticket: goal.EventKey("port"), From: "active", To: "confirm"}),
		{Ticket: "00121", To: "draft", Detail: "created (feature)", Goal: "port", Tick: 1},
		{Ticket: "00122", To: "draft", Detail: "created (feature)"},
	}
	var got []string
	for _, l := range director.LoggedOf(evs, "port", 2) {
		got = append(got, l.Command+" "+l.Job)
	}
	want := []string{"job new 00120", "job ready 00120", "job retry 00110", "job supersede 00111", "concern ", "goal done "}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("LoggedOf = %q, want %q", got, want)
	}
}
