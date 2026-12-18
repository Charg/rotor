package job_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const body = "# demo-00007 - A demo\n\nSome text.\n\n---\n\nA rule above, trailing spaces   \n"

func tk(t *testing.T, s ticket.Status) *ticket.Ticket {
	t.Helper()
	tt, err := ticket.Parse(ticket.ID{Job: 7, Number: 1}, "demo", "x", "x.md",
		[]byte("---\nstatus: "+string(s)+"\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

func TestRoundTripUnedited(t *testing.T) {
	data := "---\n# state\nstatus: in-progress # live\nblocked_by: [\"00001\", \"2\"]\nattempts: 1\nworker: 'w1'\nbranch: \"b\"\nworktree: \"\"\npr: \"\"\nkind: inbox\n---\n" + body
	f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.InProgress || f.Attempts != 1 || f.Worker != "w1" || f.Branch != "b" ||
		f.Kind != job.KindInbox || f.Derived {
		t.Errorf("parsed %+v", f)
	}
	if len(f.BlockedBy) != 2 || f.BlockedBy[0] != 1 || f.BlockedBy[1] != 2 {
		t.Errorf("blocked_by = %v", f.BlockedBy)
	}
	if string(f.Body) != body {
		t.Errorf("body = %q", f.Body)
	}
	if f.Title() != "demo-00007 - A demo" {
		t.Errorf("title = %q", f.Title())
	}
	out, err := f.Marshal()
	if err != nil || string(out) != data {
		t.Errorf("unedited marshal changed:\n%s", out)
	}
}

// Specs with and without goal and created_by round-trip unchanged, and the setters add them.
func TestGoalFieldsRoundTrip(t *testing.T) {
	for _, fm := range []string{
		"status: draft\n",
		"status: draft\ngoal: parser # the goal\ncreated_by: \"tick 14\"\n",
	} {
		data := "---\n" + fm + "---\n" + body
		f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte(data), nil)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := f.Marshal(); err != nil || string(out) != data {
			t.Errorf("unedited marshal changed:\n%s", out)
		}
		if strings.Contains(fm, "goal") && (f.Goal != "parser" || f.CreatedBy != "tick 14") {
			t.Errorf("goal = %q, created_by = %q", f.Goal, f.CreatedBy)
		}
		if !strings.Contains(fm, "goal") && (f.Goal != "" || f.CreatedBy != "") {
			t.Errorf("goal = %q, created_by = %q", f.Goal, f.CreatedBy)
		}
	}
	f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte("---\nstatus: draft\n---\n"+body), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.SetGoal("parser")
	f.SetCreatedBy("tick 2")
	out, _ := f.Marshal()
	if want := "---\nstatus: draft\ngoal: \"parser\"\ncreated_by: \"tick 2\"\n---\n" + body; string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestCheckGoal(t *testing.T) {
	data := t.TempDir()
	testutil.WriteFile(t, data, "goals/parser/goal.md", "---\nstatus: draft\n---\n# parser\n")
	for fm, want := range map[string]string{
		"":                    "",
		"goal: parser\n":      "",
		"goal: missing\n":     "names goal \"missing\", which doesn't exist",
		"goal: \"Bad One\"\n": "invalid goal slug",
	} {
		f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte("---\nstatus: draft\n"+fm+"---\n"), nil)
		if err != nil {
			t.Fatal(err)
		}
		err = job.CheckGoal(data, f)
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("CheckGoal(%q) = %v, want %q", fm, err, want)
		}
	}
}

func TestEditKeepsBodyAndComments(t *testing.T) {
	data := "---\n# state\nstatus: ready # live\nattempts: 0\n---\n" + body
	f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.SetStatus(ticket.InProgress)
	f.SetAttempts(2)
	f.SetWorker("w1")
	f.SetBlockedBy([]int{3})
	out, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	want := "---\n# state\nstatus: in-progress # live\nattempts: 2\nworker: \"w1\"\nblocked_by: [\"00003\"]\n---\n" + body
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestNoFrontmatterDerivesStatus(t *testing.T) {
	cases := []struct {
		name    string
		tickets []*ticket.Ticket
		want    ticket.Status
	}{
		{"no tickets", nil, ticket.Draft},
		{"all done", []*ticket.Ticket{tk(t, ticket.Done), tk(t, ticket.Done)}, ticket.Done},
		{"some open", []*ticket.Ticket{tk(t, ticket.Done), tk(t, ticket.Ready)}, ticket.Draft},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte(body), c.tickets)
			if err != nil {
				t.Fatal(err)
			}
			if !f.Derived || f.Status != c.want || string(f.Body) != body {
				t.Errorf("derived=%v status=%s body=%q", f.Derived, f.Status, f.Body)
			}
			out, err := f.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			want := "---\nstatus: " + string(c.want) + "\n---\n" + body
			if string(out) != want {
				t.Errorf("saved:\n%s\nwant:\n%s", out, want)
			}
			// Saving and re-reading round-trips the body byte for byte.
			again, err := job.Parse(7, "demo", "/d", "/d/spec.md", out, nil)
			if err != nil || again.Derived || again.Status != c.want || string(again.Body) != body {
				t.Errorf("re-read: %+v, %v", again, err)
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	for name, data := range map[string]string{
		"status":       "---\nstatus: nope\n---\n",
		"kind":         "---\nstatus: draft\nkind: other\n---\n",
		"blocked_by":   "---\nstatus: draft\nblocked_by: [\"00001/02\"]\n---\n",
		"merges_after": "---\nstatus: draft\nmerges_after: [\"x\"]\n---\n",
		"unclosed":     "---\nstatus: draft\n",
	} {
		if _, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte(data), nil); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestParseSerial(t *testing.T) {
	for in, want := range map[string]int{"00003": 3, "3": 3, "12345": 12345} {
		if got, err := job.ParseSerial(in); err != nil || got != want {
			t.Errorf("ParseSerial(%q) = %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "00001/02", "123456", "x"} {
		if _, err := job.ParseSerial(in); err == nil {
			t.Errorf("ParseSerial(%q): want error", in)
		}
	}
}

// root lays out three jobs: one with frontmatter, one derived, one with a broken spec.
func root(t *testing.T) string {
	t.Helper()
	r := t.TempDir()
	testutil.WriteFile(t, r, "jobs/alpha-00001/spec.md", body)
	testutil.WriteFile(t, r, "jobs/alpha-00001/issues/01-a.md", "---\ntitle: A\nstatus: done\n---\n")
	testutil.WriteFile(t, r, "jobs/alpha-00001/issues/02-b.md", "---\ntitle: B\nstatus: done\n---\n")
	testutil.WriteFile(t, r, "jobs/beta-00002/spec.md", "---\nstatus: draft\nblocked_by: [\"00001\"]\n---\n# Beta\n")
	testutil.WriteFile(t, r, "jobs/beta-00002/issues/01-c.md", "---\ntitle: C\nstatus: draft\n---\n")
	testutil.WriteFile(t, r, "jobs/broken-00003/spec.md", "---\nstatus: bogus\n---\n")
	testutil.Mkdir(t, r, "jobs", "notafeature")
	return r
}

func TestLoad(t *testing.T) {
	r := root(t)
	s, err := job.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Jobs) != 2 || len(s.Problems) != 1 {
		t.Fatalf("features=%d problems=%v", len(s.Jobs), s.Problems)
	}
	a, b := s.Get(1), s.Get(2)
	if a.Slug != "alpha" || !a.Derived || a.Status != ticket.Done || len(a.Tickets) != 2 || a.DoneTickets() != 2 {
		t.Errorf("alpha = %+v", a)
	}
	if b.Derived || b.Status != ticket.Draft || len(b.Tickets) != 1 || b.Title() != "Beta" || b.BlockedBy[0] != 1 {
		t.Errorf("beta = %+v", b)
	}
	if !strings.Contains(s.Problems[0].Path, "broken-00003") {
		t.Errorf("problem = %v", s.Problems[0])
	}
	if s.Get(9) != nil {
		t.Error("Get(9) found something")
	}
}

// TestLoadFinishedLegacyJobs loads jobs shaped like rotor-00001 and hardening-00002, run
// under the per-ticket lifecycle: specs without frontmatter, done tickets that still carry the
// legacy fields (attempts, worker, branch, worktree, pr), one of them failed. They show as done
// jobs once the failed ticket counts as ready and is checked off.
func TestLoadFinishedLegacyJobs(t *testing.T) {
	r := t.TempDir()
	legacy := func(status string) string {
		return "---\ntitle: T\nstatus: " + status + "\nblocked_by: []\nattempts: 1\nworker: \"\"\nbranch: \"\"\n" +
			"worktree: \"\"\npr: \"https://example.invalid/pull/1\"\n---\n\nbody\n"
	}
	testutil.WriteFile(t, r, "jobs/rotor-00001/spec.md", "# rotor: spec\n")
	testutil.WriteFile(t, r, "jobs/rotor-00001/issues/01-a.md", legacy("done"))
	testutil.WriteFile(t, r, "jobs/rotor-00001/issues/02-b.md", legacy("done"))
	testutil.WriteFile(t, r, "jobs/hardening-00002/spec.md", "# hardening\n")
	testutil.WriteFile(t, r, "jobs/hardening-00002/issues/01-a.md", legacy("done"))
	testutil.WriteFile(t, r, "jobs/hardening-00002/issues/02-b.md", legacy("failed"))

	s, err := job.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Problems) != 0 {
		t.Fatalf("problems = %v", s.Problems)
	}
	if f := s.Get(1); f == nil || f.Status != ticket.Done || f.DoneTickets() != 2 {
		t.Fatalf("rotor-00001 = %+v", f)
	}
	h := s.Get(2)
	if h == nil || h.Tickets[1].Status != ticket.Ready || h.Status == ticket.Done {
		t.Fatalf("hardening-00002 = %+v", h)
	}
	if err := ticket.CheckLegacyAt(r); err != nil {
		t.Fatalf("CheckLegacyAt = %v", err)
	}
}

func TestLoadNoScratch(t *testing.T) {
	s, err := job.Load(t.TempDir())
	if err != nil || len(s.Jobs) != 0 {
		t.Fatalf("Load = %+v, %v", s, err)
	}
}

func TestTransitionDerivedWritesFrontmatterAndEvent(t *testing.T) {
	r := root(t)
	// beta's sibling: a derived draft job.
	testutil.WriteFile(t, r, "jobs/gamma-00004/spec.md", body)
	f, ev, err := job.Transition(r, job.Request{Serial: 4, To: ticket.Ready, Actor: ticket.Human, Detail: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.Ready || ev.Ticket != "00004" || ev.From != "draft" || ev.To != "ready" || ev.Actor != "human" || ev.Detail != "go" {
		t.Errorf("f=%s ev=%+v", f.Status, ev)
	}
	data, err := os.ReadFile(filepath.Join(r, "jobs/gamma-00004/spec.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "---\nstatus: ready\n---\n"+body {
		t.Errorf("spec = %q", data)
	}
	evs, err := events.Read(r)
	if err != nil || len(evs) != 1 || evs[0].Ticket != "00004" {
		t.Errorf("events = %+v, %v", evs, err)
	}
}

func TestTransitionRejects(t *testing.T) {
	r := root(t)
	_, _, err := job.Transition(r, job.Request{Serial: 2, To: ticket.Ready, Actor: ticket.Worker})
	var te *ticket.TransitionError
	if !errors.As(err, &te) {
		t.Fatalf("worker draft → ready: %v", err)
	}
	if _, _, err := job.Transition(r, job.Request{Serial: 2, To: ticket.Done, Actor: ticket.Rotor}); !errors.As(err, &te) {
		t.Fatalf("draft → done: %v", err)
	}
	if _, _, err := job.Transition(r, job.Request{Serial: 2, From: ticket.Failed, To: ticket.Ready, Actor: ticket.Human}); err == nil {
		t.Fatal("From mismatch accepted")
	}
	if _, _, err := job.Transition(r, job.Request{Serial: 9, To: ticket.Ready, Actor: ticket.Human}); err == nil {
		t.Fatal("missing feature accepted")
	}
	if evs, _ := events.Read(r); len(evs) != 0 {
		t.Errorf("rejected moves logged: %+v", evs)
	}
	data, _ := os.ReadFile(filepath.Join(r, "jobs/beta-00002/spec.md"))
	if !strings.HasPrefix(string(data), "---\nstatus: draft\n") {
		t.Errorf("spec changed: %q", data)
	}
}

// TestTransitionFollowsRules drives every (from, to, actor) through Transition: exactly the moves in
// job.Check (ticket.Rules less ready → done and done → ready) succeed.
func TestTransitionFollowsRules(t *testing.T) {
	r := t.TempDir()
	actors := []ticket.Actor{ticket.Human, ticket.Worker, ticket.Rotor}
	for _, from := range ticket.Statuses {
		for _, to := range ticket.Statuses {
			for _, actor := range actors {
				testutil.WriteFile(t, r, "jobs/f-00001/spec.md", "---\nstatus: "+string(from)+"\nattempts: 2\n---\nbody\n")
				f, _, err := job.Transition(r, job.Request{Serial: 1, To: to, Actor: actor})
				want := job.Check("", from, to, actor) == nil
				if from == ticket.Failed && to == ticket.Merging {
					want = false // only a job failed at review, and this log has no failure (TestTransitionFailedToMerging)
				}
				if want != (err == nil) {
					t.Errorf("%s → %s by %s: allowed=%v err=%v", from, to, actor, want, err)
					continue
				}
				if err == nil {
					wantAttempts := 2
					if from == ticket.Failed && to == ticket.Ready {
						wantAttempts = 0
					}
					if f.Status != to || f.Attempts != wantAttempts {
						t.Errorf("%s → %s: status=%s attempts=%d", from, to, f.Status, f.Attempts)
					}
				}
			}
		}
	}
}

// TestTransitionFailedToMerging: a person moves a failed job to merging only when its last move
// into failed came from review.
func TestTransitionFailedToMerging(t *testing.T) {
	for _, tc := range []struct {
		name string
		log  []events.Event
		ok   bool
	}{
		{"failed at review", []events.Event{{Ticket: "00001", From: "review", To: "failed"}}, true},
		{"failed at grading", []events.Event{{Ticket: "00001", From: "grading", To: "failed"}}, false},
		{"failed at review, then again at grading", []events.Event{
			{Ticket: "00001", From: "review", To: "failed"}, {Ticket: "00001", From: "failed", To: "ready"},
			{Ticket: "00001", From: "grading", To: "failed"},
		}, false},
		{"another job failed at review", []events.Event{{Ticket: "00002", From: "review", To: "failed"}}, false},
		{"no failure logged", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := t.TempDir()
			testutil.WriteFile(t, r, "jobs/f-00001/spec.md", "---\nstatus: failed\n---\nbody\n")
			for _, e := range tc.log {
				if err := events.Append(r, e); err != nil {
					t.Fatal(err)
				}
			}
			f, _, err := job.Transition(r, job.Request{Serial: 1, To: ticket.Merging, Actor: ticket.Human})
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if err == nil && f.Status != ticket.Merging {
				t.Errorf("status = %s", f.Status)
			}
			if err != nil && !strings.Contains(err.Error(), "only a job failed at review") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestFailedFrom(t *testing.T) {
	evs := []events.Event{
		{Ticket: "00001", From: "grading", To: "failed"},
		{Ticket: "00001/01", From: "review", To: "failed"},
		{Ticket: "00001", From: "failed", To: "failed"},
	}
	if got := job.FailedFrom(evs, 1); got != ticket.Grading {
		t.Errorf("FailedFrom = %q", got)
	}
	if got := job.FailedFrom(evs, 2); got != "" {
		t.Errorf("FailedFrom(unfailed) = %q", got)
	}
}

func TestTransitionEditAndUpdate(t *testing.T) {
	r := root(t)
	if _, _, err := job.Transition(r, job.Request{Serial: 2, To: ticket.Ready, Actor: ticket.Human,
		Edit: func(*job.Job) error { return errors.New("boom") }}); err == nil {
		t.Fatal("edit error ignored")
	}
	if _, _, err := job.Transition(r, job.Request{Serial: 2, To: ticket.Ready, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	f, ev, err := job.Update(r, 2, ticket.Ready, ticket.Rotor, "note", func(f *job.Job) error {
		f.SetBranch("rotor/00002-beta")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.Branch != "rotor/00002-beta" || ev.From != "ready" || ev.To != "ready" {
		t.Errorf("f=%+v ev=%+v", f, ev)
	}
	if _, _, err := job.Update(r, 2, ticket.Draft, ticket.Rotor, "", nil); err == nil {
		t.Fatal("Update from wrong status accepted")
	}
	again, err := job.Find(r, 2)
	if err != nil || again.Branch != "rotor/00002-beta" || string(again.Body) != "# Beta\n" {
		t.Errorf("re-read: %+v, %v", again, err)
	}
	if evs, _ := events.Read(r); len(evs) != 2 {
		t.Errorf("events = %+v", evs)
	}
}

func TestCommitTitle(t *testing.T) {
	for _, tc := range []struct {
		name, fm, heading, want string
	}{
		{"default feat", "", "# board-ux-00005 - The board explains held work", "feat(board-ux): The board explains held work"},
		{"type fix", "type: fix\n", "# board-ux-00005 - Fix it", "fix(board-ux): Fix it"},
		{"breaking", "breaking: true\n", "# board-ux-00005 - Break it", "feat(board-ux)!: Break it"},
		{"breaking fix", "type: fix\nbreaking: true\n", "# board-ux-00005 - Both", "fix(board-ux)!: Both"},
		{"heading without prefix", "", "# Just a title", "feat(board-ux): Just a title"},
		{"another feature's prefix", "", "# other-00001 - Kept", "feat(board-ux): other-00001 - Kept"},
		{"no heading", "", "", "feat(board-ux): board-ux"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := "---\nstatus: draft\n" + tc.fm + "---\n" + tc.heading + "\n"
			f, err := job.Parse(5, "board-ux", "/d", "/d/spec.md", []byte(data), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := job.CommitTitle(f); got != tc.want {
				t.Errorf("CommitTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCommitTitleBug(t *testing.T) {
	for _, tc := range []struct{ name, fm, want string }{
		{"default fix", "kind: bug\n", "fix(crash): The board crashes"},
		{"type wins", "kind: bug\ntype: refactor\n", "refactor(crash): The board crashes"},
		{"breaking", "kind: bug\nbreaking: true\n", "fix(crash)!: The board crashes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := "---\nstatus: draft\n" + tc.fm + "---\n# crash-00006 - The board crashes\n"
			f, err := job.Parse(6, "crash", "/d", "/d/spec.md", []byte(data), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := job.CommitTitle(f); got != tc.want {
				t.Errorf("CommitTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCommitTitleChore(t *testing.T) {
	for _, tc := range []struct{ name, fm, want string }{
		{"default chore", "kind: chore\n", "chore(deps): Bump the Go modules"},
		{"type wins", "kind: chore\ntype: ci\n", "ci(deps): Bump the Go modules"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := "---\nstatus: draft\n" + tc.fm + "---\n# deps-00007 - Bump the Go modules\n"
			f, err := job.Parse(7, "deps", "/d", "/d/spec.md", []byte(data), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := job.CommitTitle(f); got != tc.want {
				t.Errorf("CommitTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoadRejectsInvalidType(t *testing.T) {
	r := t.TempDir()
	testutil.WriteFile(t, r, "jobs/demo-00001/spec.md", "---\nstatus: draft\ntype: feature\n---\n# Demo\n")
	s, err := job.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Problems) != 1 || !strings.Contains(s.Problems[0].Err.Error(), `type "feature": want one of feat, fix, docs`) {
		t.Fatalf("problems = %v", s.Problems)
	}
}

func TestTypeAndBreakingSetters(t *testing.T) {
	data := "---\nstatus: draft\n---\n" + body
	f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := f.Marshal(); string(out) != data {
		t.Fatalf("unedited spec without type or breaking changed:\n%s", out)
	}
	f.SetType("fix")
	f.SetBreaking(true)
	out, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\nstatus: draft\ntype: fix\nbreaking: true\n---\n" + body; string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	g, err := job.Parse(7, "demo", "/d", "/d/spec.md", out, nil)
	if err != nil || g.Type != "fix" || !g.Breaking {
		t.Fatalf("reparsed %+v, %v", g, err)
	}
	f.SetStatus(ticket.Ready)
	if out, _ := f.Marshal(); !strings.Contains(string(out), "type: fix\nbreaking: true\n") {
		t.Fatalf("SetStatus dropped type/breaking:\n%s", out)
	}
}

// A spec in review is in the code review stage: it loads as review and moves on to merging.
func TestReviewLoads(t *testing.T) {
	r := t.TempDir()
	testutil.WriteFile(t, r, "jobs/x-00001/spec.md", "---\nstatus: review\n---\n# X\n")
	f, err := job.Find(r, 1)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.Review {
		t.Fatalf("status = %s, want %s", f.Status, ticket.Review)
	}
	f, ev, err := job.Transition(r, job.Request{Serial: 1, To: ticket.Merging, Actor: ticket.Rotor})
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.Merging || ev.From != "review" || ev.To != "merging" {
		t.Errorf("f=%s ev=%+v", f.Status, ev)
	}
	data, err := os.ReadFile(filepath.Join(r, "jobs/x-00001/spec.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "---\nstatus: merging\n---\n# X\n" {
		t.Errorf("spec = %q", data)
	}
}

// origin names the proposal a job came from; SetOrigin writes it.
func TestOrigin(t *testing.T) {
	data := t.TempDir()
	testutil.WriteFile(t, data, "jobs/feat-00002/spec.md", "---\nstatus: draft\n---\n# Feat\n")
	f, err := job.Find(data, 2)
	if err != nil || f.Origin != "" {
		t.Fatalf("origin = %q, %v", f.Origin, err)
	}
	f.SetOrigin("00001/P3")
	if err := job.WriteFile(f); err != nil {
		t.Fatal(err)
	}
	if f, err = job.Find(data, 2); err != nil || f.Origin != "00001/P3" {
		t.Errorf("origin after write = %q, %v", f.Origin, err)
	}
}
