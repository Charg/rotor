package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// fakeOpener records the URLs it was asked to open.
type fakeOpener struct {
	mu   sync.Mutex
	urls []string
}

func (o *fakeOpener) Open(_ context.Context, url string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.urls = append(o.urls, url)
	return nil
}

func (o *fakeOpener) opened() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.urls...)
}

func prURLFor(n int) string { return fmt.Sprintf("https://github.com/o/r/pull/%d", n) }

// prBoard has merging jobs whose PRs have conflicts (00001), run tests (00002), wait for review
// (00003) and are all green with auto-merge (00004); 00005's snapshot is stale; in-progress 00006
// was bounced by its PR; ready 00007 has no PR.
func prBoard(t *testing.T, opts Options) (*Model, *fakeOpener) {
	t.Helper()
	fresh, old := now.Add(-7*time.Second), now.Add(-10*time.Minute)
	open := func(n int, s review.PRSnapshot) review.PRSnapshot {
		s.URL, s.State, s.Base, s.Head = prURLFor(30+n), review.StateOpen, "main", fmt.Sprintf("abc%04ddeadbeef", n)
		if s.CheckedAt.IsZero() {
			s.CheckedAt = fresh
		}
		s.ChangedAt = now.Add(-2 * time.Hour)
		return s
	}
	green := review.PRChecks{Passed: 4}
	snaps := map[int]review.PRSnapshot{
		1: open(1, review.PRSnapshot{Mergeable: "CONFLICTING", MergeState: "DIRTY",
			Checks: review.PRChecks{Passed: 3, Failed: 1, FailedNames: []string{"test"}}}),
		2: open(2, review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BLOCKED", Checks: review.PRChecks{Passed: 2, Pending: 2}}),
		3: open(3, review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BLOCKED", ReviewDecision: "REVIEW_REQUIRED", Checks: green}),
		4: open(4, review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "CLEAN", ReviewDecision: "APPROVED", Checks: green, AutoMerge: true}),
		5: open(5, review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BLOCKED", ReviewDecision: "REVIEW_REQUIRED",
			Checks: green, CheckedAt: old}),
		6: open(6, review.PRSnapshot{Mergeable: "MERGEABLE", ReviewDecision: "CHANGES_REQUESTED", Checks: green,
			Bounced: review.StatusChangesRequested}),
	}
	var all []*ticket.Ticket
	fs := map[int]*job.Job{}
	for n, title := range []string{"Conflicted", "Testing", "Reviewing", "Green", "Quiet", "Bounced", "Unsubmitted"} {
		serial := n + 1
		tt := tk(t, serial, 1, "f", "Only", "ready", "", fmt.Sprintf(body, "01"))
		all = append(all, tt)
		fm := "status: merging\npr: \"" + prURLFor(30+serial) + "\"\n"
		switch serial {
		case 6:
			fm = "status: in-progress\n"
		case 7:
			fm = "status: ready\n"
		}
		fs[serial] = spec(t, serial, "f", title, fm, tt)
	}
	f := files(all...)
	f.Jobs = fs
	for serial := range fs {
		f.Since[ticket.JobID(serial)] = now.Add(-time.Duration(serial) * 5 * time.Minute)
	}
	f.PRs = snaps
	o := &fakeOpener{}
	opts.Opener = o
	m := newModel(hctest.New(), opts)
	send(t, m, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	return m, o
}

func TestGoldenPRStatus(t *testing.T) {
	m, _ := prBoard(t, Options{})
	// No detail pane: room for every card.
	send(t, m, tea.WindowSizeMsg{Width: 200, Height: 34}, key("tab"), key("tab"))
	out := m.Render()
	checkSize(t, out, 200, 34)
	golden(t, "pr_status", out)
	for serial, want := range map[int]string{
		1: "PR #31 · has conflicts",
		2: "PR #32 · running tests",
		3: "PR #33 · waiting for review",
		4: "PR #34 · all green · auto-merge on",
		5: "PR #35 · waiting for review (stale)",
		6: "PR bounced: changes requested",
	} {
		if card := cardText(m, m.files.Jobs[serial]); !strings.Contains(card, want) {
			t.Errorf("card %05d lacks %q:\n%s", serial, want, card)
		}
	}
	if card := cardText(m, m.files.Jobs[7]); strings.Contains(card, "PR") {
		t.Errorf("card without a PR shows one:\n%s", card)
	}
	// Tones: conflicts red, running blue, waiting amber, green green, stale dim.
	for serial, st := range map[int]string{
		1: stErrText.Render("x"), 2: phaseStyles[hc.PhaseWorking].Render("x"), 3: stHeld.Render("x"),
		4: phaseStyles[hc.PhaseIdle].Render("x"), 5: stDim.Render("x"), 6: stErrText.Render("x"),
	} {
		prefix, _, _ := strings.Cut(st, "x")
		if line := m.prLine(m.files.Jobs[serial]); !strings.HasPrefix(line, prefix) {
			t.Errorf("%05d PR line %q isn't styled %q", serial, line, prefix)
		}
	}

	// Narrow: the row carries the label after the status.
	send(t, m, tea.WindowSizeMsg{Width: 108, Height: 24})
	out = m.Render()
	golden(t, "pr_status_narrow", out)
	if !strings.Contains(ansi.Strip(out), "PR #31 · has conflicts") {
		t.Errorf("narrow row lacks the PR status:\n%s", ansi.Strip(out))
	}
}

func TestPRStatusTestsFailedDetail(t *testing.T) {
	m, _ := prBoard(t, Options{})
	s := m.files.PRs[1]
	s.Mergeable, s.MergeState = "MERGEABLE", "BLOCKED"
	s.Checks.FailedNames = []string{"test", "lint"}
	m.files.PRs[1] = s
	if card := cardText(m, m.files.Jobs[1]); !strings.Contains(card, "PR #31 · tests failed: test, lint") {
		t.Errorf("card:\n%s", card)
	}
}

func TestPRSectionInDetailAndView(t *testing.T) {
	m, _ := prBoard(t, Options{})
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 50})
	m.sel = ticket.JobID(1)
	// The status line names the PR and its status; tab expands its refs and checks.
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "PR #31 ✗ has conflicts") {
		t.Errorf("status line lacks the PR:\n%s", out)
	}
	send(t, m, key("tab"))
	want := []string{
		"pr https://github.com/o/r/pull/31", "has conflicts", "checks 3 passed · 1 failed (test) · 0 pending",
		"review none", "base main · head abc0001", "checked 7s ago · unchanged for 2h",
	}
	out := ansi.Strip(m.Render())
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("detail lacks %q:\n%s", w, out)
		}
	}
	// The job view's spec entry has the same section.
	send(t, m, key("enter"))
	if m.viewing != 1 {
		t.Fatalf("viewing %d", m.viewing)
	}
	out = ansi.Strip(m.Render())
	golden(t, "pr_feature_view", m.Render())
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("feature view lacks %q:\n%s", w, out)
		}
	}
	send(t, m, key("esc"))
	m.sel = ticket.JobID(3)
	out = ansi.Strip(m.Render())
	for _, w := range []string{"review review required", "checks 4 passed · 0 failed · 0 pending"} {
		if !strings.Contains(out, w) {
			t.Errorf("detail of 00003 lacks %q:\n%s", w, out)
		}
	}
	m.sel = ticket.JobID(5)
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "checked 10m ago · unchanged for 2h (stale)") {
		t.Errorf("stale detail:\n%s", out)
	}
	m.sel = ticket.JobID(6)
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "bounced: changes requested") {
		t.Errorf("bounced detail:\n%s", out)
	}
}

func TestOpenPRKey(t *testing.T) {
	// A read-only board allows it: it changes nothing.
	m, o := prBoard(t, Options{ReadOnly: true})
	send(t, m, tea.WindowSizeMsg{Width: 200, Height: 30})
	m.sel = ticket.JobID(3)
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "o open PR") {
		t.Errorf("footer lacks the o hint:\n%s", out)
	}
	send(t, m, key("o"))
	if got := o.opened(); len(got) != 1 || got[0] != prURLFor(33) {
		t.Fatalf("opened %q", got)
	}
	if m.noticeErr || m.notice != "opened "+prURLFor(33) {
		t.Fatalf("notice %q (err %v)", m.notice, m.noticeErr)
	}
	// A bounced job has forgotten its PR: o opens the snapshot's.
	m.sel = ticket.JobID(6)
	send(t, m, key("o"))
	if got := o.opened(); len(got) != 2 || got[1] != prURLFor(36) {
		t.Fatalf("opened %q", got)
	}
	// No PR: a notice, and nothing opened.
	m.sel = ticket.JobID(7)
	if out := ansi.Strip(m.Render()); strings.Contains(out, "o open PR") {
		t.Errorf("o hint on a feature with no PR")
	}
	send(t, m, key("o"))
	if got := o.opened(); len(got) != 2 {
		t.Fatalf("opened %q for a feature with no PR", got)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "has no PR") {
		t.Fatalf("notice %q (err %v)", m.notice, m.noticeErr)
	}
	// In the job view too.
	m.sel = ticket.JobID(4)
	send(t, m, key("enter"), key("o"))
	if got := o.opened(); len(got) != 3 || got[2] != prURLFor(34) {
		t.Fatalf("opened %q from the feature view", got)
	}
}

func TestClickPRLineOpensPR(t *testing.T) {
	m, o := prBoard(t, Options{})
	send(t, m, tea.WindowSizeMsg{Width: 200, Height: 30})
	x, y := at(t, m, "PR #32 · running tests", 0)
	click(t, m, x+2, y)
	if got := o.opened(); len(got) != 1 || got[0] != prURLFor(32) {
		t.Fatalf("opened %q", got)
	}
	if m.sel != ticket.JobID(2) {
		t.Errorf("selected %s, want 00002", m.sel)
	}
}

func TestLoadFilesReadsPRSnapshots(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, ".scratch/f-00001/issues/01-a.md", "A", "ready")
	if _, err := review.SavePRSnapshot(root, ticket.JobID(1), review.PRSnapshot{URL: prURLFor(9), State: "OPEN"}, now); err != nil {
		t.Fatal(err)
	}
	f, err := LoadFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.PRs[1].URL; got != prURLFor(9) {
		t.Fatalf("PRs = %+v", f.PRs)
	}
	if !relevant(root, root+"/.rotor/pr/00001-00.json") {
		t.Error("a PR snapshot change isn't relevant to the board")
	}
}
