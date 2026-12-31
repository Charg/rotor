package board

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func writeTicket(t *testing.T, root, rel, title, status string) {
	t.Helper()
	testutil.WriteFile(t, root, rel, fmt.Sprintf("---\ntitle: %s\nstatus: %s\n---\n", title, status))
}

func TestLoadSince(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, "jobs/rotor-00001/issues/01-one.md", "One", "done")
	writeTicket(t, root, "jobs/rotor-00001/issues/02-two.md", "Two", "ready")
	testutil.WriteFile(t, root, "jobs/feat-00002/spec.md", "---\nstatus: in-progress\n---\n# Feat\n")
	testutil.WriteFile(t, root, "jobs/other-00003/spec.md", "---\nstatus: ready\n---\n# Other\n")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, e := range []events.Event{
		{TS: at, Ticket: "00002", From: "ready", To: "in-progress"},
		{TS: at.Add(time.Hour), Ticket: "00003", From: "draft", To: "in-progress"},
		{TS: at, Ticket: "00001/01", From: "ready", To: "done"},
		{TS: at.Add(time.Hour), Ticket: "00001/01", From: "done", To: "ready"},
		{TS: at.Add(2 * time.Hour), Ticket: "00001/01", From: "ready", To: "done"},
	} {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, grade.VerdictDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, grade.VerdictDir, "00001-01.json"), []byte(`{"verdict":"needs_revision","criteria":[{"text":"x","met":false}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Load(root)
	if err != nil || f.Err != nil {
		t.Fatalf("Load: %v / %v", err, f.Err)
	}
	if got := f.Since[ticket.ID{Job: 1, Number: 1}]; !got.Equal(at.Add(2 * time.Hour)) {
		t.Errorf("since(01) = %v, want the last transition into done", got)
	}
	if got := f.Since[ticket.ID{Job: 1, Number: 2}]; got.IsZero() {
		t.Error("since(02): want the file's mtime")
	}
	if got := f.Since[ticket.JobID(2)]; !got.Equal(at) {
		t.Errorf("since(00002) = %v, want its transition into in-progress", got)
	}
	if got := f.Since[ticket.JobID(3)]; got.IsZero() || got.Equal(at.Add(time.Hour)) {
		t.Errorf("since(00003) = %v, want the spec's mtime: the event is not into its status", got)
	}
	if v := f.Verdicts[ticket.ID{Job: 1, Number: 1}]; v.Verdict != "needs_revision" || len(v.Criteria) != 1 {
		t.Errorf("verdict = %+v", v)
	}
}

// Every board reads the reconciler's last decision from its record, whether or not it hosts the
// reconciler; a corrupt record is a warning, not a failure.
func TestLoadDecision(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, "jobs/rotor-00001/issues/01-one.md", "One", "ready")
	f, err := Load(root)
	if err != nil || f.Err != nil || f.Decision != nil {
		t.Fatalf("no record: decision %+v, %v / %v", f.Decision, err, f.Err)
	}
	testutil.WriteFile(t, root, "state/reconcile/last.json", `{
  "at": "2026-01-02T15:00:00Z",
  "checked": "2026-01-02T15:01:00Z",
  "waiting": [{"id": "00002", "kind": "overlap", "on": ["00001"], "paths": ["internal/tui/**"],
    "reason": "touches overlap 00001", "since": "2026-01-02T14:50:00Z"}],
  "next": ["dispatch 00003"]
}`)
	f, err = Load(root)
	if err != nil || f.Err != nil {
		t.Fatalf("Load: %v / %v", err, f.Err)
	}
	w, ok := f.Decision.Wait(ticket.JobID(2))
	if !ok || w.Kind != reconcile.WaitOverlap || len(w.On) != 1 || w.On[0] != ticket.JobID(1) ||
		w.Paths[0] != "internal/tui/**" || w.Since.IsZero() || f.Decision.Next[0] != "dispatch 00003" {
		t.Errorf("decision = %+v", f.Decision)
	}

	testutil.WriteFile(t, root, "state/reconcile/last.json", "{oops")
	f, err = Load(root)
	if err != nil || f.Err == nil || f.Decision != nil || f.Store.Get(ticket.ID{Job: 1, Number: 1}) == nil {
		t.Errorf("corrupt record: decision %+v, %v / %v", f.Decision, err, f.Err)
	}
}

func TestLoadEscalations(t *testing.T) {
	root := t.TempDir()
	if err := escalate.Append(root, escalate.Record{Key: "k", Event: escalate.Failed, Subject: "00001", State: escalate.Queued}); err != nil {
		t.Fatal(err)
	}
	f, err := Load(root)
	if err != nil || f.Err != nil {
		t.Fatal(err, f.Err)
	}
	if len(f.Escalations) != 1 || f.Escalations[0].Subject != "00001" {
		t.Errorf("escalations %+v", f.Escalations)
	}
}

// A bug's whole-unit verdict loads under the job's own ID; a feature's never does.
func TestLoadUnitVerdict(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, "jobs/crash-00001/spec.md", "---\nstatus: grading\nkind: bug\n---\n# Crash\n")
	testutil.WriteFile(t, root, "jobs/feat-00002/spec.md", "---\nstatus: grading\n---\n# Feat\n")
	v := `{"verdict":"needs_revision","criteria":[{"text":"fails without the fix","met":false}],"feedback":"no"}`
	testutil.WriteFile(t, root, "state/verdicts/00001.json", v)
	testutil.WriteFile(t, root, "state/verdicts/00002.json", v)
	f, err := Load(root)
	if err != nil || f.Err != nil {
		t.Fatal(err, f.Err)
	}
	if got, ok := f.Verdicts[ticket.JobID(1)]; !ok || got.Verdict != "needs_revision" {
		t.Errorf("bug verdict = %+v, %v", got, ok)
	}
	if _, ok := f.Verdicts[ticket.JobID(2)]; ok {
		t.Error("a per-ticket feature got a whole-unit verdict")
	}
}

func TestLoadReadsPRSnapshots(t *testing.T) {
	const url = "https://github.com/acme/rotor/pull/9"
	root := t.TempDir()
	writeTicket(t, root, "jobs/f-00001/issues/01-a.md", "A", "ready")
	if _, err := merge.SavePRSnapshot(root, ticket.JobID(1), merge.PRSnapshot{URL: url, State: "OPEN"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.PRs[1].URL; got != url {
		t.Fatalf("PRs = %+v", f.PRs)
	}
}

func TestReadReport(t *testing.T) {
	dir := t.TempDir()
	write := func(kind string) *job.Job {
		t.Helper()
		f, err := job.Parse(9, "why", dir, dir+"/spec.md", []byte("---\nstatus: done\nkind: "+kind+"\n---\n# Why\n"), nil)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	spike := write("spike")
	if _, ok := readReport(spike); ok {
		t.Error("a report before report.md exists")
	}
	lines := strings.Repeat("line\n", ReportPreview+3)
	if err := os.WriteFile(dir+"/report.md", []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := readReport(spike)
	if !ok || r.Path != dir+"/report.md" || len(r.Preview) != ReportPreview {
		t.Errorf("report = %+v, %v", r, ok)
	}
	if _, ok := readReport(write("chore")); ok {
		t.Error("a chore has a report")
	}
	unfinished, err := job.Parse(9, "why", dir, dir+"/spec.md", []byte("---\nstatus: in-progress\nkind: spike\n---\n# Why\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := readReport(unfinished); ok {
		t.Error("an unfinished spike has a report")
	}
}
