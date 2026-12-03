package review_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

var stallT0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// stalls lists the stalls logged for feature 00001.
func stalls(t *testing.T, root string) []events.Event {
	t.Helper()
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []events.Event
	for _, e := range evs {
		if e.Ticket == id1.String() && strings.HasPrefix(e.Detail, escalate.StallPrefix) {
			out = append(out, e)
		}
	}
	return out
}

// detected is what escalate finds for the project now.
func detected(t *testing.T, root string) []string {
	t.Helper()
	store, err := feature.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range escalate.Detect(store, evs) {
		if e.Event == escalate.Stalled {
			out = append(out, e.Line())
		}
	}
	return out
}

// A PR blocked on something rotor doesn't recognise (say a missing approval) is escalated once
// stall_after passes, exactly once per head, across restarts.
func TestStallEscalatesOncePerHead(t *testing.T) {
	p := newChecksProject(t, 0)
	p.view(head, "MERGEABLE", "BLOCKED", "REVIEW_REQUIRED")
	p.checks(list(check("test", "pass", firstFail)))
	for _, after := range []time.Duration{0, time.Hour, 5*time.Hour + 59*time.Minute} {
		p.now = stallT0.Add(after)
		p.watch(t)
	}
	if got := stalls(t, p.cfg.Root); len(got) != 0 {
		t.Fatalf("stalled before stall_after: %+v", got)
	}
	p.now = stallT0.Add(6 * time.Hour)
	p.watch(t)
	got := stalls(t, p.cfg.Root)
	if len(got) != 1 {
		t.Fatalf("stalls %d, want 1", len(got))
	}
	for _, want := range []string{prURL, head, "6h0m0s", "BLOCKED", "REVIEW_REQUIRED"} {
		if !strings.Contains(got[0].Detail, want) {
			t.Errorf("detail lacks %q: %s", want, got[0].Detail)
		}
	}
	if got[0].From != "review" || got[0].To != "review" {
		t.Errorf("event %+v", got[0])
	}
	if d := detected(t, p.cfg.Root); len(d) != 1 || d[0] != "rotor: stalled 00001 - see rotor feature show 00001" {
		t.Fatalf("escalations %q", d)
	}
	// Later passes (each a fresh watcher, as after a restart) log no second stall for this head,
	// even after the merge state moves and settles again.
	for _, after := range []time.Duration{7 * time.Hour, 30 * time.Hour} {
		p.now = stallT0.Add(after)
		p.watch(t)
	}
	p.view(head, "MERGEABLE", "UNSTABLE", "REVIEW_REQUIRED")
	p.watch(t)
	p.now = stallT0.Add(40 * time.Hour)
	p.watch(t)
	if got := stalls(t, p.cfg.Root); len(got) != 1 {
		t.Fatalf("stalls %d, want 1 per head", len(got))
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.Review {
		t.Fatalf("status %s", s)
	}
}

// A new head, or a move in merge state, starts the clock again.
func TestStallTimerResets(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "pending", "")))
	p.view(head, "MERGEABLE", "BLOCKED", "")
	p.now = stallT0
	p.watch(t)
	p.view(head, "MERGEABLE", "UNSTABLE", "")
	p.now = stallT0.Add(4 * time.Hour)
	p.watch(t)
	p.now = stallT0.Add(8 * time.Hour) // 8h since the first pass, 4h in this state
	p.watch(t)
	if got := stalls(t, p.cfg.Root); len(got) != 0 {
		t.Fatalf("stalled though the merge state moved: %+v", got)
	}
	p.view("fff9999", "MERGEABLE", "UNSTABLE", "")
	p.now = stallT0.Add(11 * time.Hour)
	p.watch(t)
	p.now = stallT0.Add(16 * time.Hour) // 12h in UNSTABLE, 5h at this head
	p.watch(t)
	if got := stalls(t, p.cfg.Root); len(got) != 0 {
		t.Fatalf("stalled though the head moved: %+v", got)
	}
	p.now = stallT0.Add(17 * time.Hour)
	p.watch(t)
	if got := stalls(t, p.cfg.Root); len(got) != 1 || !strings.Contains(got[0].Detail, "fff9999") {
		t.Fatalf("stalls %+v, want one for the new head", got)
	}
}

func TestStallAfterConfigured(t *testing.T) {
	p := newChecksProject(t, 0)
	p.cfg.StallAfter = 30 * time.Minute
	p.checks(list(check("test", "pending", "")))
	p.view(head, "MERGEABLE", "BLOCKED", "")
	p.now = stallT0
	p.watch(t)
	p.now = stallT0.Add(30 * time.Minute)
	p.watch(t)
	if got := stalls(t, p.cfg.Root); len(got) != 1 {
		t.Fatalf("stalls %d, want 1", len(got))
	}
}
