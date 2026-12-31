package action

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func env(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

// directorEnv is a tick of goal port.
var directorEnv = map[string]string{role.Env: role.Director, role.GoalEnv: "port", role.TickEnv: "3"}

// TestDirectorMay: a director acts on its own jobs only, never fails one, and leaves everyone
// else alone.
func TestDirectorMay(t *testing.T) {
	own := &job.Job{Serial: 5, Goal: "port", CreatedBy: "tick 2"}
	mates := &job.Job{Serial: 6, Goal: "port"}                      // its goal's, written by a person
	other := &job.Job{Serial: 7, Goal: "docs", CreatedBy: "tick 1"} // another goal's director's
	adhoc := &job.Job{Serial: 8}
	person := map[string]string{}
	mgmt := map[string]string{role.Env: "mgmt"}
	worker := map[string]string{role.Env: role.Director, role.GoalEnv: "port", "ROTOR_JOB": "00005"}
	allowedVerbs := []Verb{VerbReady, VerbRetry, VerbPark, VerbSupersede, VerbEdit, VerbTell}
	for _, c := range []struct {
		name string
		env  map[string]string
		f    *job.Job
		ok   []Verb // the verbs allowed; every other verb is refused
	}{
		{"director, own job", directorEnv, own, allowedVerbs},
		{"director, goal job it didn't create", directorEnv, mates, nil},
		{"director, another goal's job", directorEnv, other, nil},
		{"director, ad-hoc job", directorEnv, adhoc, nil},
		{"director with no goal", map[string]string{role.Env: role.Director}, own, nil},
		{"person", person, mates, append(allowedVerbs, VerbFail)},
		{"mgmt", mgmt, other, append(allowedVerbs, VerbFail)},
		{"worker with a director role", worker, adhoc, append(allowedVerbs, VerbFail)},
	} {
		for _, v := range append(allowedVerbs, VerbFail) {
			err := DirectorMay(env(c.env), c.f, v)
			if want := slices.Contains(c.ok, v); (err == nil) != want {
				t.Errorf("%s: %s job %s: err = %v, want allowed=%v", c.name, v, c.f.ID(), err, want)
			}
		}
	}
	err := DirectorMay(env(directorEnv), mates, VerbReady)
	if err == nil || !strings.Contains(err.Error(), "rotor job relate") || !strings.Contains(err.Error(), "didn't create") {
		t.Errorf("refusal = %v, want it to say why and point at rotor job relate", err)
	}
	if err := DirectorMay(env(directorEnv), own, VerbFail); err == nil || !strings.Contains(err.Error(), "never fails") {
		t.Errorf("fail own job: err = %v", err)
	}
}

// relateProject writes draft job 00004 and jobs 00001 (merging) and 00002 (draft, merges after
// 00004 when cyclic).
func relateProject(t *testing.T, fm4 string, cyclic bool) string {
	t.Helper()
	root := t.TempDir()
	testutil.WriteFile(t, root, "jobs/four-00004/spec.md", "---\n"+fm4+"---\n# Four\n")
	testutil.WriteFile(t, root, "jobs/one-00001/spec.md", "---\nstatus: merging\n---\n# One\n")
	two := "---\nstatus: draft\n---\n# Two\n"
	if cyclic {
		two = "---\nstatus: draft\nblocked_by: [\"00004\"]\n---\n# Two\n"
	}
	testutil.WriteFile(t, root, "jobs/two-00002/spec.md", two)
	return root
}

func TestRelateJob(t *testing.T) {
	root := relateProject(t, "status: draft\nblocked_by: [\"00001\"]\n", false)
	res, err := RelateJob(root, ticket.Director, 4, []int{1, 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.BlockedBy, []int{1, 2}) || len(res.MergesAfter) != 0 {
		t.Errorf("res = %+v", res)
	}
	f, _ := job.Find(root, 4)
	if !slices.Equal(f.BlockedBy, []int{1, 2}) || f.Status != ticket.Draft {
		t.Errorf("job = %v %v", f.Status, f.BlockedBy)
	}
	evs, _ := events.Read(root)
	if len(evs) != 1 || evs[0].Actor != "director" || evs[0].From != "draft" || evs[0].To != "draft" ||
		!strings.Contains(evs[0].Detail, "blocked_by +00001, 00002") {
		t.Errorf("events = %+v", evs)
	}
	if _, err := RelateJob(root, ticket.Human, 4, nil, []int{1}); err == nil || !strings.Contains(err.Error(), "both blocked_by and merges_after") {
		t.Errorf("merges_after on a blocker: err = %v", err)
	}
}

func TestRelateJobRefuses(t *testing.T) {
	dispatched := events.Event{Ticket: "00004", From: "ready", To: "in-progress"}
	for _, c := range []struct {
		name   string
		fm     string
		cyclic bool
		log    []events.Event
		bb, ma []int
		want   string
	}{
		{"nothing named", "status: draft\n", false, nil, nil, nil, "--blocked-by or --merges-after"},
		{"itself", "status: draft\n", false, nil, []int{4}, nil, "itself"},
		{"missing", "status: draft\n", false, nil, nil, []int{9}, "no job 00009"},
		{"cycle", "status: draft\n", true, nil, []int{2}, nil, "cycle"},
		{"in progress", "status: in-progress\n", false, nil, []int{1}, nil, "only a draft job"},
		{"ready, dispatched before", "status: ready\n", false, []events.Event{dispatched}, []int{1}, nil, "dispatched before"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := relateProject(t, c.fm, c.cyclic)
			for _, e := range c.log {
				if err := events.Append(root, e); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := RelateJob(root, ticket.Director, 4, c.bb, c.ma); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
			if evs, _ := events.Read(root); len(evs) != len(c.log) {
				t.Errorf("a refused relate logged %+v", evs[len(c.log):])
			}
		})
	}
	// A ready job never dispatched may be related.
	root := relateProject(t, "status: ready\n", false)
	if _, err := RelateJob(root, ticket.Director, 4, nil, []int{1}); err != nil {
		t.Errorf("ready, never dispatched: %v", err)
	}
}

// A director readies, parks and retries its own job with its tickets: the rules allow it.
func TestDirectorMovesOwnJob(t *testing.T) {
	root := jobProject(t, "status: draft\ngoal: port\ncreated_by: tick 2\n")
	writeGoal(t, root, "port", "status: active\n")
	if _, err := ReadyJob(root, nil, "", ticket.Director, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := ParkJob(root, ticket.Director, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := FailJob(root, ticket.Director, 4, "no"); err == nil {
		t.Error("the rules let a director fail a job")
	}
	// A failed job never dispatched parks too.
	if _, err := ReadyJob(root, nil, "", ticket.Director, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := FailJob(root, ticket.Human, 4, "held"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParkJob(root, ticket.Director, 4); err != nil {
		t.Fatal(err)
	}
}

func TestSupersedeJob(t *testing.T) {
	root := relateProject(t, "status: failed\n", false)
	if _, err := SupersedeJob(root, ticket.Human, 4, nil); err == nil || !strings.Contains(err.Error(), "--by") {
		t.Errorf("no --by: err = %v", err)
	}
	if _, err := SupersedeJob(root, ticket.Human, 4, []int{9}); err == nil || !strings.Contains(err.Error(), "no job 00009") {
		t.Errorf("missing replacement: err = %v", err)
	}
	if _, err := SupersedeJob(root, ticket.Human, 1, []int{2}); err == nil || !strings.Contains(err.Error(), "is merging, not failed") {
		t.Errorf("a merging job: err = %v", err)
	}
	ev, err := SupersedeJob(root, ticket.Director, 4, []int{1, 2, 1}) // a repeat is dropped
	if err != nil || ev.To != "superseded" || ev.Detail != "superseded by 00001, 00002" {
		t.Fatalf("supersede = %+v, %v", ev, err)
	}
	f, _ := job.Find(root, 4)
	if f.Status != ticket.Superseded || !slices.Equal(f.SupersededBy, []int{1, 2}) {
		t.Errorf("job = %s %v", f.Status, f.SupersededBy)
	}
	// Final: nothing moves it on.
	if _, err := RetryJob(root, nil, "", ticket.Human, 4); err == nil {
		t.Error("a superseded job was retried")
	}
	// Readying or relating a job straight at a superseded one is refused: name its replacements.
	testutil.WriteFile(t, root, "jobs/five-00005/spec.md", "---\nstatus: draft\nkind: spike\nblocked_by: [\"00004\"]\n---\n# Five\n\n## Questions\n")
	if _, err := ReadyJob(root, nil, "", ticket.Human, 5); err == nil || !strings.Contains(err.Error(), "superseded by 00001, 00002") {
		t.Errorf("ready at a superseded job: err = %v", err)
	}
	testutil.WriteFile(t, root, "jobs/five-00005/spec.md", "---\nstatus: draft\nkind: spike\n---\n# Five\n\n## Questions\n")
	if _, err := RelateJob(root, ticket.Human, 5, nil, []int{4}); err == nil || !strings.Contains(err.Error(), "superseded") {
		t.Errorf("relate at a superseded job: err = %v", err)
	}
}
