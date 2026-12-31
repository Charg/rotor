package cost_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
)

func TestGoalRefs(t *testing.T) {
	evs := []events.Event{
		{Ticket: "goal:port", Detail: "director tick 1 t1, session s1"},
		{Ticket: "goal:port", Detail: "director fork of tick 1 t2, session s2"},
		{Ticket: "goal:other", Detail: "director tick 1 t3, session s3"},
		{Ticket: "00007", Detail: "director tick 2 t4, session s4"},
		{Ticket: "goal:port", Detail: "tick 2: retrying; director tick 2 t5, session s5"},
		{Ticket: "goal:port", Detail: "director tick 1 t1, session s1"},
	}
	want := []cost.Ref{
		{Session: "s1", Role: cost.RoleDirector, Subject: cost.SubjectTick, Round: 1},
		{Session: "s2", Role: cost.RoleDirector, Subject: cost.SubjectFork, Round: 1},
		{Session: "s5", Role: cost.RoleDirector, Subject: cost.SubjectTick, Round: 2},
	}
	if got := cost.GoalRefs(evs, "port"); !reflect.DeepEqual(got, want) {
		t.Fatalf("GoalRefs =\n%+v\nwant\n%+v", got, want)
	}
	if refs := cost.Refs(evs, 7); len(refs) != 0 {
		t.Errorf("Refs counted a director note as a job's: %+v", refs)
	}
}

// goalTranscript writes session id's transcript under config directory dir from testdata file src.
func goalTranscript(t *testing.T, dir, id, src string) string {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "projects", "-home-x-wt", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A goal's spend sums its jobs' sessions, a reaped job's from its digest, and its ticks' and
// forks'. A second pass reads nothing that didn't change; a running session that grew is
// summarised again.
func TestGoalSpend(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	const one = 0.02186 // testdata/opus.jsonl
	running := goalTranscript(t, dir, "w1", "testdata/opus.jsonl")
	goalTranscript(t, dir, "t1", "testdata/opus.jsonl")
	goalTranscript(t, dir, "f1", "testdata/opus.jsonl")
	goalTranscript(t, dir, "other", "testdata/opus.jsonl")
	// Job 8 was reaped: its worker's transcript is gone, its digest has it.
	reaped := cost.Session{Requests: 3, Dollars: cost.Dollars{Total: 5}}
	if _, err := cost.Write(data, cost.Digest{Serial: 8, Sessions: []cost.Entry{
		{ID: "w2", Role: cost.RoleWorker, Round: 1, Session: &reaped},
	}}); err != nil {
		t.Fatal(err)
	}
	evs := []events.Event{
		{Ticket: "00007", From: "ready", To: "in-progress", Detail: "worker t1, session w1"},
		{Ticket: "00008", From: "ready", To: "in-progress", Detail: "worker t2, session w2"},
		{Ticket: "00008", Detail: "grade: grader t3 for 00008, session gone"},
		{Ticket: "00009", From: "ready", To: "in-progress", Detail: "worker t4, session other"},
		{Ticket: "goal:port", Detail: "director tick 1 t5, session t1"},
		{Ticket: "goal:port", Detail: "director fork of tick 1 t6, session f1"},
	}
	c := cost.NewSpendCache(dir, data)
	clock := time.Now()
	c.Now = func() time.Time { return clock }
	g := cost.Goal{Slug: "port", Jobs: []int{7, 8}}
	sp, err := cost.GoalSpend(evs, g, c)
	if err != nil {
		t.Fatal(err)
	}
	if !near(sp.Jobs.Dollars.Total, one+5) || sp.Jobs.Sessions != 2 {
		t.Errorf("jobs = %+v, want $%v over 2 sessions", sp.Jobs, one+5)
	}
	if !near(sp.Ticks.Dollars.Total, 2*one) || sp.Ticks.Sessions != 2 {
		t.Errorf("ticks = %+v, want $%v over 2 sessions", sp.Ticks, 2*one)
	}
	if !near(sp.Dollars(), 3*one+5) || sp.Missing != 1 {
		t.Errorf("spend = $%v, missing %d; want $%v, 1 missing", sp.Dollars(), sp.Missing, 3*one+5)
	}
	finds, sums := c.Counts()
	if sums != 3 {
		t.Errorf("summaries = %d, want 3", sums)
	}

	// Unchanged: nothing is found or summarised again, the missing session neither until
	// MissRetry has passed.
	if again, err := cost.GoalSpend(evs, g, c); err != nil || !reflect.DeepEqual(again, sp) {
		t.Fatalf("second pass = %+v, %v; want %+v", again, err, sp)
	}
	if f, s := c.Counts(); s != sums || f != finds {
		t.Errorf("second pass: finds %d → %d, summaries %d → %d; want none", finds, f, sums, s)
	}
	clock = clock.Add(cost.MissRetry)
	if again, err := cost.GoalSpend(evs, g, c); err != nil || !reflect.DeepEqual(again, sp) {
		t.Fatalf("pass after MissRetry = %+v, %v; want %+v", again, err, sp)
	}
	if f, s := c.Counts(); s != sums || f != finds+1 {
		t.Errorf("after MissRetry: finds %d → %d, summaries %d → %d; want the missing one looked for again", finds, f, sums, s)
	}

	// The running worker spent more: only it is summarised again.
	f, err := os.OpenFile(running, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"assistant","timestamp":"2026-12-01T10:05:00.000Z","message":{"id":"msg_9","model":"claude-opus-5-5","usage":{"input_tokens":0,"output_tokens":1000}}}
`)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(running, later, later); err != nil {
		t.Fatal(err)
	}
	// With Fresh, the growth waits until the summary is that old.
	c.Fresh = time.Hour
	if stale, err := cost.GoalSpend(evs, g, c); err != nil || !reflect.DeepEqual(stale, sp) {
		t.Errorf("within Fresh = %+v, %v; want the old %+v", stale, err, sp)
	}
	clock = clock.Add(time.Hour)
	grown, err := cost.GoalSpend(evs, g, c)
	if err != nil {
		t.Fatal(err)
	}
	if !near(grown.Dollars(), sp.Dollars()+1000*20e-6) {
		t.Errorf("after growth = $%v, want $%v", grown.Dollars(), sp.Dollars()+1000*20e-6)
	}
	if _, s := c.Counts(); s != sums+1 {
		t.Errorf("summaries = %d, want %d: only the grown session again", s, sums+1)
	}

	// A rewritten digest is read again; a deleted one leaves its gone session missing.
	reaped.Dollars.Total = 6
	if _, err := cost.Write(data, cost.Digest{Serial: 8, Sessions: []cost.Entry{
		{ID: "w2", Role: cost.RoleWorker, Round: 1, Session: &reaped},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(cost.DigestPath(data, 8), later, later); err != nil {
		t.Fatal(err)
	}
	redone, err := cost.GoalSpend(evs, g, c)
	if err != nil || !near(redone.Dollars(), grown.Dollars()+1) {
		t.Errorf("after the digest changed = $%v, %v; want $%v", redone.Dollars(), err, grown.Dollars()+1)
	}
	if err := os.Remove(cost.DigestPath(data, 8)); err != nil {
		t.Fatal(err)
	}
	undigested, err := cost.GoalSpend(evs, g, c)
	if err != nil || !near(undigested.Dollars(), grown.Dollars()-5) || undigested.Missing != 2 {
		t.Errorf("without the digest = $%v, missing %d, %v; want $%v, 2 missing", undigested.Dollars(), undigested.Missing, err, grown.Dollars()-5)
	}
}

// A session logged on one of a job's tickets (<serial>/<NN>) counts toward the job.
func TestGoalSpendTicketEvents(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	goalTranscript(t, dir, "w1", "testdata/opus.jsonl")
	goalTranscript(t, dir, "w2", "testdata/opus.jsonl")
	evs := []events.Event{
		{Ticket: "00007/01", Detail: "worker t1, session w1"},
		{Ticket: "00070/01", Detail: "worker t2, session w2"},
	}
	sp, err := cost.GoalSpend(evs, cost.Goal{Slug: "port", Jobs: []int{7}}, cost.NewSpendCache(dir, data))
	if err != nil {
		t.Fatal(err)
	}
	if sp.Jobs.Sessions != 1 || !near(sp.Dollars(), 0.02186) {
		t.Errorf("spend = %+v, want job 7's ticket session alone", sp)
	}
}

// A transcript that moved is found again.
func TestSpendCacheFindsMovedTranscript(t *testing.T) {
	dir := t.TempDir()
	p := goalTranscript(t, dir, "s", "testdata/opus.jsonl")
	c := cost.NewSpendCache(dir, t.TempDir())
	if _, err := c.Session("s"); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dir, "projects", "-other", "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p, moved); err != nil {
		t.Fatal(err)
	}
	if s, err := c.Session("s"); err != nil || s.Requests != 2 {
		t.Fatalf("Session after move = %+v, %v", s, err)
	}
	if f, _ := c.Counts(); f != 2 {
		t.Errorf("finds = %d, want 2", f)
	}
}
