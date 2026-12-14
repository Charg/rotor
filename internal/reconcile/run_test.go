package reconcile

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/home"
)

// A write under the data directory's state/ or jobs/ wakes the reconciler, even when the data
// directory doesn't exist yet when it starts; one in the main checkout doesn't.
// (The legacy .rotor and .scratch names below are what the main checkout must no longer hold.)
func TestWatchFilesWakesOnDataDir(t *testing.T) {
	checkout, data := t.TempDir(), filepath.Join(t.TempDir(), "proj")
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

	time.Sleep(100 * time.Millisecond)
	drain()
	write(checkout, filepath.Join(".rotor", "events.jsonl"))
	write(checkout, filepath.Join(".scratch", "f-00001", "spec.md"))
	select {
	case <-woke:
		t.Error("a write in the main checkout woke the reconciler")
	case <-time.After(300 * time.Millisecond):
	}
}
