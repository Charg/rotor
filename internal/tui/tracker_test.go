package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// trackerBoard has ready job 00001 with tracker refs (a closes key, a refs key and a refs URL) and
// ready job 00002 with none, under a [tracker] url.
func trackerBoard(t *testing.T, opts Options) (*Model, *fakeOpener) {
	t.Helper()
	t1 := tk(t, 1, 1, "f", "Only", "ready", "", "")
	t2 := tk(t, 2, 1, "g", "Only", "ready", "", "")
	f := files(t1, t2)
	f.Jobs = map[int]*job.Job{
		1: spec(t, 1, "f", "Linked", "status: ready\nrefs: [\"LIN-1\", \"https://x.example/issues/9\"]\ncloses: [\"LIN-2\"]\n", t1),
		2: spec(t, 2, "g", "Unlinked", "status: ready\n", t2),
	}
	for serial := range f.Jobs {
		f.Since[ticket.JobID(serial)] = now.Add(-5 * time.Minute)
	}
	o := &fakeOpener{}
	opts.Opener = o
	opts.Config.Tracker.URL = "https://linear.app/acme/issue/{key}"
	m := newModel(hctest.New(), opts)
	send(t, m, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	return m, o
}

func TestTrackerKey(t *testing.T) {
	// A read-only board allows it: it changes nothing.
	m, o := trackerBoard(t, Options{ReadOnly: true})
	send(t, m, tea.WindowSizeMsg{Width: 200, Height: 30})
	m.sel = ticket.JobID(1)
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "t tracker") {
		t.Errorf("footer lacks the t hint:\n%s", out)
	}
	send(t, m, key("t"))
	want := []string{"https://linear.app/acme/issue/LIN-2", "https://linear.app/acme/issue/LIN-1", "https://x.example/issues/9"}
	if got := o.opened(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("opened %q, want %q", got, want)
	}
	if m.noticeErr || m.notice != "opened "+strings.Join(want, ", ") {
		t.Fatalf("notice %q (err %v)", m.notice, m.noticeErr)
	}
	// No refs: no hint, and t says so and opens nothing.
	m.sel = ticket.JobID(2)
	if out := ansi.Strip(m.Render()); strings.Contains(out, "t tracker") {
		t.Errorf("t hint on a job with no refs:\n%s", out)
	}
	send(t, m, key("t"))
	if got := o.opened(); len(got) != 3 {
		t.Fatalf("opened %q for a job with no refs", got)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "has no tracker refs") {
		t.Fatalf("notice %q (err %v)", m.notice, m.noticeErr)
	}
	// It is in the ? overlay.
	send(t, m, key("?"))
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "tracker") {
		t.Errorf("help overlay lacks t:\n%s", out)
	}
}

func TestCardRefs(t *testing.T) {
	for _, tt := range []struct{ fm, want string }{
		{"", ""},
		{"refs: [\"LIN-1\"]\n", "LIN-1"},
		{"refs: [\"LIN-1\"]\ncloses: [\"https://x.example/issues/9/\"]\n", "9 +1"},
		{"refs: [\"https://x.example\"]\n", "x.example"},
	} {
		if got := cardRefs(spec(t, 1, "f", "T", "status: ready\n"+tt.fm)); got != tt.want {
			t.Errorf("cardRefs(%q) = %q, want %q", tt.fm, got, tt.want)
		}
	}
}

// The job view's facts name each ref.
func TestTrackerFacts(t *testing.T) {
	m, _ := trackerBoard(t, Options{})
	facts := ansi.Strip(strings.Join(m.jobFacts(m.files.Jobs[1]), "\n"))
	if !strings.Contains(facts, "closes LIN-2 · refs LIN-1 · refs https://x.example/issues/9") {
		t.Errorf("facts:\n%s", facts)
	}
}

func TestGoldenTrackerRefs(t *testing.T) {
	m, _ := trackerBoard(t, Options{})
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.sel = ticket.JobID(1)
	golden(t, "tracker_refs", m.Render())
	send(t, m, key("tab"))
	golden(t, "tracker_refs_expanded", m.Render())
}
