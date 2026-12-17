package reconcile

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// A write under the data directory's state/ or jobs/ wakes the reconciler, even when the data
// directory doesn't exist yet when it starts. What doesn't wake it is TestRelevantDataDir's.
func TestWatchFilesWakesOnDataDir(t *testing.T) {
	data := filepath.Join(t.TempDir(), "proj")
	woke := make(chan struct{}, 16)
	go watchFiles(t.Context(), data, func() { woke <- struct{}{} })

	drain := func() {
		for {
			select {
			case <-woke:
			default:
				return
			}
		}
	}
	write := func(dir, rel string) {
		t.Helper()
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(time.Now().String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// wakes writes rel under data until a pass is triggered: the watcher starts, and adds new
	// directories, asynchronously.
	wakes := func(rel string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			drain()
			write(data, rel)
			select {
			case <-woke:
				return
			case <-time.After(50 * time.Millisecond):
			case <-deadline:
				t.Fatalf("a write to %s didn't wake the reconciler", rel)
			}
		}
	}
	wakes(filepath.Join(home.State, "events.jsonl"))
	wakes(filepath.Join(home.Jobs, "f-00001", "spec.md"))
	wakes(filepath.Join(home.Jobs, "f-00001", "issues", "01-a.md"))
	wakes(filepath.Join(home.State, "results", "00001.md"))

}

// A job moving to done (its PR landed) wakes the reconciler, so the next pass watches the repo's
// other merging jobs within the debounce (TestLandingUpdatesBehindPRsNextPass).
func TestWatchFilesWakesOnJobDone(t *testing.T) {
	data := t.TempDir()
	spec := filepath.Join(data, home.Jobs, "f-00001", "spec.md")
	issue := filepath.Join(data, home.Jobs, "f-00001", "issues", "01-a.md")
	for path, text := range map[string]string{
		spec:  "---\nstatus: merging\n---\n\n# F\n",
		issue: "---\ntitle: A\nstatus: done\n---\n\n# A\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	woke := make(chan struct{}, 64)
	go watchFiles(t.Context(), data, func() { woke <- struct{}{} })
	// The watcher starts asynchronously: wait until it sees a write before the one under test.
	probe := filepath.Join(data, home.State, "probe")
	deadline := time.After(5 * time.Second)
	for started := false; !started; {
		if err := os.MkdirAll(filepath.Dir(probe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(probe, []byte(time.Now().String()), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case <-woke:
			started = true
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			t.Fatal("the watcher never started")
		}
	}
	time.Sleep(50 * time.Millisecond)
	for len(woke) > 0 {
		<-woke
	}
	if _, _, err := job.Transition(data, job.Request{Serial: 1, To: ticket.Done, Actor: ticket.Rotor, Detail: "PR merged"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-woke:
	case <-time.After(5 * time.Second):
		t.Fatal("a job moving to done didn't wake the reconciler")
	}
}

// relevant picks the writes that can change a pass: anything under the data directory's jobs/,
// goals/ or state/ but the lock files and the pass's own record; nothing outside it, the main checkout's
// legacy directories included.
func TestRelevantDataDir(t *testing.T) {
	base := t.TempDir()
	data, checkout := filepath.Join(base, "proj"), filepath.Join(base, "checkout")
	for _, c := range []struct {
		path string
		want bool
	}{
		{filepath.Join(data, home.State, "events.jsonl"), true},
		{filepath.Join(data, home.State, "results", "00001.md"), true},
		{filepath.Join(data, home.Jobs, "f-00001", "spec.md"), true},
		{filepath.Join(data, home.Jobs), true},
		{filepath.Join(data, home.Goals), true},
		{filepath.Join(data, home.Goals, "parser", "goal.md"), true},
		{filepath.Join(data, home.Goals, "parser", "steering.md"), true},
		{filepath.Join(data, home.State, "lock"), false},
		{filepath.Join(data, ticket.LockFile), false},
		{filepath.Join(data, RecordDir), false},
		{filepath.Join(data, RecordDir, "pass.json"), false},
		{filepath.Join(data, home.CheckoutFile), false},
		{filepath.Join(data, "other", "x"), false},
		{filepath.Join(checkout, home.LegacyState, "events.jsonl"), false},
		{filepath.Join(checkout, home.LegacyJobs, "f-00001", "spec.md"), false},
	} {
		if got := relevant(data, c.path); got != c.want {
			t.Errorf("relevant(%s) = %v, want %v", c.path, got, c.want)
		}
	}
}
