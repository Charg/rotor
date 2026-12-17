package job

import (
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// Concurrent creators never share a serial: New picks it under the ticket lock.
func TestNewConcurrentSerials(t *testing.T) {
	data := t.TempDir()
	testutil.WriteFile(t, data, "jobs/old-00007/spec.md", "---\nstatus: done\n---\n# old\n")
	const n = 8
	var wg sync.WaitGroup
	serials := make([]int, n)
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			f, _, err := New(data, NewRequest{Slug: "same", Actor: ticket.Human})
			errs[i] = err
			if f != nil {
				serials[i] = f.Serial
			}
		})
	}
	wg.Wait()
	seen := map[int]bool{}
	for i, s := range serials {
		if errs[i] != nil {
			t.Fatalf("New %d: %v", i, errs[i])
		}
		if seen[s] || s <= 7 {
			t.Errorf("serial %d given twice or not past 7: %v", s, serials)
		}
		seen[s] = true
	}
	store, err := Load(data)
	if err != nil || len(store.Problems) != 0 || len(store.Jobs) != n+1 {
		t.Fatalf("store = %d jobs, %v, %v", len(store.Jobs), store.Problems, err)
	}
	evs, _ := events.Read(data)
	if len(evs) != n || evs[0].To != "draft" || evs[0].From != "" || !strings.HasPrefix(evs[0].Detail, CreatedDetail) {
		t.Errorf("events = %+v", evs)
	}
}

// Each kind's skeleton is a draft that parses and has the sections its playbook needs.
func TestNewSkeletons(t *testing.T) {
	data := t.TempDir()
	for _, kind := range DispatchedKinds() {
		f, _, err := New(data, NewRequest{Kind: kind, Slug: "a-" + kind, Title: "Do " + kind, Repo: "api", Actor: ticket.Human})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if f.Status != ticket.Draft || f.Playbook().Kind != kind || f.Repo != "api" || f.Goal != "" || f.CreatedBy != "" {
			t.Errorf("%s: job = %+v", kind, f)
		}
		if missing := MissingSections(f); len(missing) != 0 {
			t.Errorf("%s: skeleton lacks %v", kind, missing)
		}
		if want := "a-" + kind + "-" + f.ID() + " - Do " + kind; f.Title() != want {
			t.Errorf("%s: title = %q, want %q", kind, f.Title(), want)
		}
		if strings.Contains(string(f.raw), "goal:") || strings.Contains(string(f.raw), "created_by") {
			t.Errorf("%s: an ad-hoc job names a goal:\n%s", kind, f.raw)
		}
	}
}

// A director's tick stamps goal and created_by.
func TestNewGoalStamp(t *testing.T) {
	data := t.TempDir()
	if _, err := goal.Create(data, "port", ""); err != nil {
		t.Fatal(err)
	}
	f, _, err := New(data, NewRequest{Slug: "split", Goal: "port", Tick: 4, Actor: ticket.Director})
	if err != nil {
		t.Fatal(err)
	}
	if f.Goal != "port" || f.CreatedBy != "tick 4" {
		t.Errorf("goal, created_by = %q, %q", f.Goal, f.CreatedBy)
	}
	if err := CheckGoal(data, f); err != nil {
		t.Error(err)
	}
}

func TestNewRefuses(t *testing.T) {
	data := t.TempDir()
	for name, c := range map[string]struct {
		req  NewRequest
		want string
	}{
		"inbox":        {NewRequest{Kind: KindInbox, Slug: "x"}, "can't be created"},
		"unknown kind": {NewRequest{Kind: "epic", Slug: "x"}, "unknown kind"},
		"bad slug":     {NewRequest{Slug: "Fix Login"}, "invalid job slug"},
		"no slug":      {NewRequest{}, "invalid job slug"},
		"no goal":      {NewRequest{Slug: "x", Goal: "nope", Tick: 1}, "doesn't exist"},
	} {
		if _, _, err := New(data, c.req); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
	if store, _ := Load(data); len(store.Jobs) != 0 {
		t.Errorf("a refused New created %d jobs", len(store.Jobs))
	}
}
