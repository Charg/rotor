package main

import (
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/limit"
)

// rotor limit prints the account hold, read-only; rotor resume clears it, early for a usage limit
// and as the only way for an expired login, and says what it lowered.
func TestLimitAndResume(t *testing.T) {
	repo, wt := readyProject(t)
	data := dataDir(t, repo)
	t.Setenv("USER", "chris")
	if out, _, err := run(t, "-C", wt, "limit"); err != nil || strings.TrimSpace(out) != "no hold" {
		t.Fatalf("limit: %q, %v", out, err)
	}
	a := limit.Agent{Terminal: "t1", Role: "worker", Job: "00001", Turn: 2}
	b := limit.Backoff{Limit: time.Hour, Throttle: 5 * time.Minute}
	if _, err := limit.Raise(data, cost.Refused{Kind: cost.RefusalLimit, RateLimitType: "five_hour"}, a, b, time.Now()); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", wt, "limit")
	if err != nil || !strings.Contains(out, "usage limit (five_hour) since ") || !strings.Contains(out, "lifts at ") ||
		!strings.Contains(out, "interrupted: worker t1") {
		t.Fatalf("limit: %q, %v", out, err)
	}
	out, _, err = run(t, "-C", wt, "resume")
	if err != nil || !strings.Contains(out, "lowered the account hold (usage limit (five_hour))") {
		t.Fatalf("resume: %q, %v", out, err)
	}
	if s, _ := limit.Read(data); s.Up() || len(s.Escalated) != 0 {
		t.Errorf("after resume: %+v", s)
	}

	// An auth hold holds whatever the time; rotor resume lowers it with the pause.
	if _, err := limit.Raise(data, cost.Refused{Kind: cost.RefusalAuth}, a, b, time.Now().Add(-1000*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, held, _ := limit.Held(data, time.Now()); !held {
		t.Fatal("auth hold doesn't hold")
	}
	if _, _, err := run(t, "-C", wt, "pause"); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "-C", wt, "resume")
	if err != nil || !strings.Contains(out, "lowered the pause and the account hold (expired login)") {
		t.Fatalf("resume: %q, %v", out, err)
	}
	if _, held, _ := limit.Held(data, time.Now()); held {
		t.Error("still held")
	}
	if out, _, _ := run(t, "-C", wt, "resume"); !strings.HasPrefix(out, "not paused, and no account hold") {
		t.Errorf("second resume: %q", out)
	}
	evs, _ := events.Read(data)
	var cleared []string
	for _, e := range evs {
		if strings.HasPrefix(e.Detail, limit.ClearedPrefix) {
			cleared = append(cleared, e.Actor+": "+e.Detail)
		}
	}
	if want := []string{"human: limit: hold cleared by chris: usage limit (five_hour)", "human: limit: hold cleared by chris: expired login"}; strings.Join(cleared, "|") != strings.Join(want, "|") {
		t.Errorf("cleared events = %q, want %q", cleared, want)
	}
}
