package main

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/pause"
)

// rotor pause and resume only set a flag, so they work while a board holds the lock.
func TestPauseResumeWhileBoardHoldsLock(t *testing.T) {
	repo, wt := readyProject(t)
	t.Setenv("USER", "chris")
	release, held, err := lock.Try(dataDir(t, repo))
	if err != nil || !held {
		t.Fatalf("take lock: held=%v err=%v", held, err)
	}
	defer release()

	out, _, err := run(t, "-C", wt, "pause")
	if err != nil || !strings.HasPrefix(out, "paused by chris at ") {
		t.Fatalf("pause: %q, %v", out, err)
	}
	s, ok, err := pause.Read(dataDir(t, repo))
	if err != nil || !ok || s.By != "chris" || s.At.IsZero() {
		t.Errorf("flag = %+v, %v, %v", s, ok, err)
	}
	if out, _, _ := run(t, "-C", wt, "pause"); !strings.HasPrefix(out, "already paused by chris") {
		t.Errorf("second pause: %q", out)
	}

	out, _, err = run(t, "-C", wt, "resume")
	if err != nil || !strings.HasPrefix(out, "resumed") {
		t.Fatalf("resume: %q, %v", out, err)
	}
	if _, ok, _ := pause.Read(dataDir(t, repo)); ok {
		t.Error("still paused")
	}
	if out, _, _ := run(t, "-C", wt, "resume"); !strings.HasPrefix(out, "not paused, and no account hold") {
		t.Errorf("second resume: %q", out)
	}

	evs, _ := events.Read(dataDir(t, repo))
	var details []string
	for _, e := range evs {
		details = append(details, e.Actor+": "+e.Detail)
	}
	if want := []string{"human: paused by chris", "human: resumed by chris"}; strings.Join(details, "|") != strings.Join(want, "|") {
		t.Errorf("events = %q, want %q", details, want)
	}

	// A worker may not.
	t.Setenv("ROTOR_JOB", "00001")
	if _, _, err := run(t, "-C", wt, "pause"); err == nil || !strings.Contains(err.Error(), "workers may not pause") {
		t.Errorf("worker pause: %v", err)
	}
}
