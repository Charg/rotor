package cost_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
)

func TestRefs(t *testing.T) {
	evs := []events.Event{
		{Ticket: "00007", From: "ready", To: "in-progress", Detail: "worker t1, session w1"},
		{Ticket: "00008", From: "ready", To: "in-progress", Detail: "worker t9, session other"},
		{Ticket: "00007", From: "in-progress", To: "grading"},
		{Ticket: "00007", Detail: "grade: grader t2 for 00007/01, session g1; grader t3 for 00007/02, session g2"},
		{Ticket: "00007", Detail: "grade: 00007/02: no verdict; retrying with grader t4, session g3"},
		{Ticket: "00007", Detail: "grade: grader t2 for 00007/01, session g1; 00007/02: no verdict: bad; json; retrying with grader t8, session g4"},
		{Ticket: "00007", From: "grading", To: "in-progress"},
		{Ticket: "00007", From: "in-progress", To: "in-progress", Detail: "redispatched: died; worker t5, session w2"},
		{Ticket: "00007", From: "in-progress", To: "grading"},
		{Ticket: "00007", Detail: "grade: grader t6 for 00007, session u1"},
		{Ticket: "00007", From: "grading", To: "review"},
		{Ticket: "00007", Detail: "review: reviewer correctness t10, session r1; reviewer rotor-invariants t11, session r2"},
		{Ticket: "00007", Detail: "review: rotor-invariants: no findings written; retrying with reviewer rotor-invariants t12, session r3"},
		{Ticket: "00007", Detail: "review: judge t13, session j1"},
		{Ticket: "00007", Detail: "review: judge: invalid report: not JSON; retrying with judge t14, session j2"},
		{Ticket: "00007", Detail: "reap: terminals t1 t2, worktree 00007"},
		{Ticket: "00007", From: "ready", To: "in-progress", Detail: "worker t7"}, // no session
	}
	want := []cost.Ref{
		{Session: "w1", Role: cost.RoleWorker, Round: 1},
		{Session: "g1", Role: cost.RoleGrader, Subject: "00007/01", Round: 1},
		{Session: "g2", Role: cost.RoleGrader, Subject: "00007/02", Round: 1},
		{Session: "g3", Role: cost.RoleGrader, Subject: "00007/02", Round: 1},
		{Session: "g4", Role: cost.RoleGrader, Subject: "00007/02", Round: 1},
		{Session: "w2", Role: cost.RoleWorker, Round: 2},
		{Session: "u1", Role: cost.RoleGrader, Subject: cost.SubjectUnit, Round: 2},
		{Session: "r1", Role: cost.RoleReviewer, Subject: "correctness", Round: 2},
		{Session: "r2", Role: cost.RoleReviewer, Subject: "rotor-invariants", Round: 2},
		{Session: "r3", Role: cost.RoleReviewer, Subject: "rotor-invariants", Round: 2},
		{Session: "j1", Role: cost.RoleJudge, Round: 2},
		{Session: "j2", Role: cost.RoleJudge, Round: 2},
	}
	if got := cost.Refs(evs, 7); !reflect.DeepEqual(got, want) {
		t.Fatalf("Refs =\n%+v\nwant\n%+v", got, want)
	}
}

func TestBuildAndWrite(t *testing.T) {
	transcripts := map[string]string{"w": "testdata/opus.jsonl", "g": "testdata/mixed.jsonl"}
	find := func(id string) (string, error) {
		if p, ok := transcripts[id]; ok {
			return p, nil
		}
		return "", cost.ErrNoTranscript
	}
	refs := []cost.Ref{
		{Session: "w", Role: cost.RoleWorker, Round: 1},
		{Session: "g", Role: cost.RoleGrader, Subject: "00007/01", Round: 1},
		{Session: "gone", Role: cost.RoleGrader, Subject: "00007/02", Round: 1},
	}
	d := cost.Build(cost.Job{Serial: 7, Slug: "x", Kind: "feature", Tickets: 2}, refs, find)
	if len(d.Sessions) != 3 || !d.Sessions[2].Missing || d.Sessions[2].Session != nil || d.Missing != 1 {
		t.Fatalf("sessions = %+v", d.Sessions)
	}
	if w := d.Totals.Roles[cost.RoleWorker]; w.Sessions != 1 || !near(w.Dollars.Total, 0.02186) {
		t.Errorf("worker total = %+v", w)
	}
	if g := d.Totals.Roles[cost.RoleGrader]; g.Sessions != 1 || !near(g.Dollars.Total, 32.73) {
		t.Errorf("grader total = %+v", g)
	}
	if a := d.Totals.All; a.Sessions != 2 || a.Requests != 4 || !near(a.Dollars.Total, 32.75186) || a.Tokens.Output != 2000150 {
		t.Errorf("all = %+v", a)
	}

	root := t.TempDir()
	if wrote, err := cost.Write(root, d); err != nil || !wrote {
		t.Fatalf("Write = %v, %v", wrote, err)
	}
	path := cost.DigestPath(root, 7)
	if path != filepath.Join(root, "state/costs/00007.json") {
		t.Errorf("DigestPath = %s", path)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if wrote, err := cost.Write(root, d); err != nil || wrote {
		t.Fatalf("second Write = %v, %v; want no write", wrote, err)
	}
	if fi, _ := os.Stat(path); !fi.ModTime().Equal(old) {
		t.Errorf("unchanged digest rewritten")
	}
}

func TestBuildUnreadableTranscript(t *testing.T) {
	d := cost.Build(cost.Job{Serial: 1}, []cost.Ref{{Session: "s", Role: cost.RoleWorker}},
		func(string) (string, error) { return "testdata/does-not-exist.jsonl", nil })
	if e := d.Sessions[0]; e.Error == "" || e.Missing || d.Missing != 1 || d.Totals.All.Sessions != 0 {
		t.Fatalf("digest = %+v", d)
	}
}

// Reviewer and judge sessions count under their own roles.
func TestBuildReviewRoles(t *testing.T) {
	find := func(id string) (string, error) {
		if id == "gone" {
			return "", cost.ErrNoTranscript
		}
		return "testdata/opus.jsonl", nil
	}
	refs := []cost.Ref{
		{Session: "w", Role: cost.RoleWorker, Round: 1},
		{Session: "r1", Role: cost.RoleReviewer, Subject: "correctness", Round: 1},
		{Session: "r2", Role: cost.RoleReviewer, Subject: "security", Round: 1},
		{Session: "gone", Role: cost.RoleReviewer, Subject: "tests", Round: 1},
		{Session: "j", Role: cost.RoleJudge, Round: 1},
	}
	d := cost.Build(cost.Job{Serial: 7, Slug: "x", Kind: "feature", Tickets: 1}, refs, find)
	if d.Sessions[1].Role != cost.RoleReviewer || d.Sessions[1].Subject != "correctness" || d.Sessions[4].Role != cost.RoleJudge {
		t.Errorf("sessions = %+v", d.Sessions)
	}
	w := d.Totals.Roles[cost.RoleWorker]
	if r := d.Totals.Roles[cost.RoleReviewer]; r.Sessions != 2 || !near(r.Dollars.Total, 2*w.Dollars.Total) {
		t.Errorf("reviewer total = %+v", r)
	}
	if j := d.Totals.Roles[cost.RoleJudge]; j.Sessions != 1 || !near(j.Dollars.Total, w.Dollars.Total) {
		t.Errorf("judge total = %+v", j)
	}
	if a := d.Totals.All; a.Sessions != 4 || !near(a.Dollars.Total, 4*w.Dollars.Total) {
		t.Errorf("all = %+v", a)
	}
	if row := cost.Sum([]cost.Digest{d}, nil).Jobs[0]; !near(row.Review, 3*w.Dollars.Total) {
		t.Errorf("stats row = %+v", row)
	}
}

// A job's digest resolves every session through one listing of projects/ (reap passes an Index).
func TestBuildThroughIndex(t *testing.T) {
	dir := t.TempDir()
	opus, err := os.ReadFile("testdata/opus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var refs []cost.Ref
	for i, project := range []string{"-home-x-wt-00007", "-home-x-wt-00007", "-home-x-wt-00007-review"} {
		id := fmt.Sprintf("%d0000000-1111-4222-8333-444455556666", i)
		p := filepath.Join(dir, "projects", project, id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, opus, 0o644); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, cost.Ref{Session: id, Role: cost.RoleWorker, Round: 1})
	}
	refs = append(refs, cost.Ref{Session: "90000000-1111-4222-8333-444455556666", Role: cost.RoleGrader, Round: 1})
	x := cost.NewIndex(dir)
	d := cost.Build(cost.Job{Serial: 7}, refs, x.Find)
	if d.Totals.All.Sessions != 3 || d.Missing != 1 || !d.Sessions[3].Missing {
		t.Fatalf("digest = %+v", d)
	}
	if n := x.Listings(); n != 1 {
		t.Fatalf("Listings = %d, want 1", n)
	}
}
