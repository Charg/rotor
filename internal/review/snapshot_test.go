package review_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

func TestStatus(t *testing.T) {
	green := review.PRChecks{Passed: 4}
	failing := review.PRChecks{Passed: 3, Failed: 1, FailedNames: []string{"test"}}
	pending := review.PRChecks{Passed: 3, Pending: 1}
	open := func(s review.PRSnapshot) review.PRSnapshot {
		s.State = review.StateOpen
		return s
	}
	for _, tc := range []struct {
		name string
		snap review.PRSnapshot
		want review.PRStatus
	}{
		{"merged", review.PRSnapshot{State: review.StateMerged, Mergeable: "CONFLICTING"},
			review.PRStatus{Label: "merged", Tone: review.ToneGood}},
		{"closed", review.PRSnapshot{State: review.StateClosed, Checks: failing},
			review.PRStatus{Label: "closed", Tone: review.ToneBad}},
		{"conflicting", open(review.PRSnapshot{Mergeable: "CONFLICTING", MergeState: "DIRTY"}),
			review.PRStatus{Label: "has conflicts", Tone: review.ToneBad}},
		{"dirty with failing checks", open(review.PRSnapshot{Mergeable: "UNKNOWN", MergeState: "DIRTY", Checks: failing}),
			review.PRStatus{Label: "has conflicts", Tone: review.ToneBad}},
		{"tests failed", open(review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BLOCKED", Checks: failing}),
			review.PRStatus{Label: "tests failed", Tone: review.ToneBad, Detail: "test"}},
		{"rerunning", open(review.PRSnapshot{Mergeable: "MERGEABLE", Checks: failing, Rerun: true}),
			review.PRStatus{Label: "rerunning tests", Tone: review.ToneWorking, Detail: "test"}},
		{"running", open(review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BEHIND", Checks: pending}),
			review.PRStatus{Label: "running tests", Tone: review.ToneWorking}},
		{"behind", open(review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BEHIND", Checks: green,
			ReviewDecision: "REVIEW_REQUIRED"}),
			review.PRStatus{Label: "behind base", Tone: review.ToneWorking}},
		{"changes requested", open(review.PRSnapshot{Mergeable: "MERGEABLE", Checks: green, ReviewDecision: "CHANGES_REQUESTED"}),
			review.PRStatus{Label: "changes requested", Tone: review.ToneBad}},
		{"waiting for review", open(review.PRSnapshot{Mergeable: "MERGEABLE", Checks: green, ReviewDecision: "REVIEW_REQUIRED"}),
			review.PRStatus{Label: "waiting for review", Tone: review.ToneWaiting}},
		{"all green", open(review.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "CLEAN", Checks: green, ReviewDecision: "APPROVED"}),
			review.PRStatus{Label: "all green", Tone: review.ToneGood}},
		{"all green auto-merge", open(review.PRSnapshot{Mergeable: "MERGEABLE", Checks: green, AutoMerge: true}),
			review.PRStatus{Label: "all green · auto-merge on", Tone: review.ToneGood}},
		{"unknown", open(review.PRSnapshot{Mergeable: "UNKNOWN", Checks: green}),
			review.PRStatus{Label: "checking", Tone: review.ToneWorking}},
		{"nothing known", open(review.PRSnapshot{}),
			review.PRStatus{Label: "checking", Tone: review.ToneWorking}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := review.Status(tc.snap); got != tc.want {
				t.Fatalf("Status = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPRStatusText(t *testing.T) {
	s := review.PRStatus{Label: "tests failed", Detail: "test, lint"}
	if got := s.Text(); got != "tests failed: test, lint" {
		t.Fatalf("Text = %q", got)
	}
}

func TestSnapshotStaleAndNumber(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	s := review.PRSnapshot{URL: "https://github.com/o/r/pull/33", CheckedAt: now.Add(-review.StaleAfter)}
	if s.Stale(now) {
		t.Fatal("stale at exactly StaleAfter")
	}
	if !s.Stale(now.Add(time.Second)) {
		t.Fatal("not stale past StaleAfter")
	}
	if n := s.Number(); n != "33" {
		t.Fatalf("Number = %q", n)
	}
}

func TestSavePRSnapshotOnlyOnChange(t *testing.T) {
	root := t.TempDir()
	t0 := time.Date(2026, 12, 3, 14, 40, 2, 0, time.UTC)
	s := review.PRSnapshot{URL: prURL, State: review.StateOpen, Checks: review.PRChecks{Pending: 1}}
	if wrote, err := review.SavePRSnapshot(root, id1, s, t0); err != nil || !wrote {
		t.Fatalf("first save: wrote %v, %v", wrote, err)
	}
	// Same again, soon after: not written.
	if wrote, err := review.SavePRSnapshot(root, id1, s, t0.Add(10*time.Second)); err != nil || wrote {
		t.Fatalf("unchanged save: wrote %v, %v", wrote, err)
	}
	// Same again, a refresh interval later: checked_at moves, changed_at doesn't.
	t1 := t0.Add(review.SnapshotRefresh)
	if wrote, err := review.SavePRSnapshot(root, id1, s, t1); err != nil || !wrote {
		t.Fatalf("refresh: wrote %v, %v", wrote, err)
	}
	got := loadSnapshot(t, root)
	if !got.CheckedAt.Equal(t1) || !got.ChangedAt.Equal(t0) {
		t.Fatalf("checked %s changed %s, want %s and %s", got.CheckedAt, got.ChangedAt, t1, t0)
	}
	// A changed input moves both.
	s.Checks = review.PRChecks{Passed: 1}
	t2 := t1.Add(5 * time.Second)
	if wrote, err := review.SavePRSnapshot(root, id1, s, t2); err != nil || !wrote {
		t.Fatalf("changed: wrote %v, %v", wrote, err)
	}
	if got := loadSnapshot(t, root); !got.CheckedAt.Equal(t2) || !got.ChangedAt.Equal(t2) {
		t.Fatalf("checked %s changed %s, want both %s", got.CheckedAt, got.ChangedAt, t2)
	}
	if snaps := review.LoadPRSnapshots(root); len(snaps) != 1 || snaps[id1.Feature].Checks.Passed != 1 {
		t.Fatalf("LoadPRSnapshots = %+v", snaps)
	}
	if err := review.RemovePRSnapshot(root, id1); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := review.LoadPRSnapshot(root, id1); ok || err != nil {
		t.Fatalf("after remove: ok %v, %v", ok, err)
	}
	if err := review.RemovePRSnapshot(root, id1); err != nil {
		t.Fatalf("removing twice: %v", err)
	}
}

func loadSnapshot(t *testing.T, root string) review.PRSnapshot {
	t.Helper()
	s, ok, err := review.LoadPRSnapshot(root, id1)
	if err != nil || !ok {
		t.Fatalf("snapshot: ok %v, %v", ok, err)
	}
	return s
}

// viewJSON sets the whole of what gh pr view reports.
func (p *checksProject) viewJSON(out string) {
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	p.gh.replies[viewCmd] = ghReply{out: out}
}

func TestWatcherWritesSnapshot(t *testing.T) {
	p := newChecksProject(t, 0)
	p.now = time.Date(2026, 12, 3, 14, 40, 2, 0, time.UTC)
	p.viewJSON(`{"state": "OPEN", "headRefOid": "` + head + `", "baseRefName": "main", "mergeable": "MERGEABLE",
		"mergeStateStatus": "BLOCKED", "reviewDecision": "REVIEW_REQUIRED", "autoMergeRequest": {"mergeMethod": "SQUASH"}}`)
	p.checks(list(check("test", "pass", firstFail), check("lint", "pending", ""), check("vet", "pass", firstFail)))
	p.watch(t)

	if c := p.gh.called("pr view"); c == nil || c[len(c)-1] != "state,headRefOid,baseRefName,mergeable,mergeStateStatus,reviewDecision,autoMergeRequest" {
		t.Fatalf("gh pr view called as %q", c)
	}
	got := loadSnapshot(t, p.cfg.Root)
	want := review.PRSnapshot{
		URL: prURL, State: "OPEN", Head: head, Base: "main", Mergeable: "MERGEABLE", MergeState: "BLOCKED",
		ReviewDecision: "REVIEW_REQUIRED", AutoMerge: true, Checks: review.PRChecks{Pending: 1, Passed: 2},
		CheckedAt: p.now, ChangedAt: p.now,
	}
	if !snapshotsEqual(got, want) {
		t.Fatalf("snapshot\n got %+v\nwant %+v", got, want)
	}
	if s := review.Status(got); s.Label != "running tests" {
		t.Fatalf("status %+v", s)
	}

	// An unchanged pass doesn't rewrite the file.
	path := review.PRSnapshotPath(p.cfg.Root, id1)
	before := modTime(t, path)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	p.now = p.now.Add(20 * time.Second)
	p.watch(t)
	if !modTime(t, path).Equal(old) {
		t.Fatalf("unchanged pass rewrote the snapshot (was %s)", before)
	}

	// The checks finish: changed_at moves.
	p.checks(list(check("test", "pass", firstFail), check("lint", "pass", laterFail), check("vet", "pass", firstFail)))
	p.now = p.now.Add(10 * time.Second)
	p.watch(t)
	got = loadSnapshot(t, p.cfg.Root)
	if !got.ChangedAt.Equal(p.now) || got.Checks.Passed != 3 || got.Checks.Pending != 0 {
		t.Fatalf("after checks pass: %+v", got)
	}
	if s := review.Status(got); s.Label != "waiting for review" {
		t.Fatalf("status %+v", s)
	}
}

func TestWatcherSnapshotRerun(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "fail", firstFail), check("lint", "pass", firstFail)))
	p.watch(t)
	got := loadSnapshot(t, p.cfg.Root)
	if !got.Rerun || got.Checks.Failed != 1 || !slices.Equal(got.Checks.FailedNames, []string{"test"}) {
		t.Fatalf("snapshot %+v", got)
	}
	if s := review.Status(got); s.Label != "rerunning tests" || s.Detail != "test" {
		t.Fatalf("status %+v", s)
	}
}

func TestWatcherSnapshotBouncedByChecks(t *testing.T) {
	p := newChecksProject(t, 1)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	if s := status(t, p.cfg.Root).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
	if got := loadSnapshot(t, p.cfg.Root); got.Bounced != "tests failed" || got.URL != prURL {
		t.Fatalf("snapshot %+v, want bounced: tests failed", got)
	}
}

func TestWatcherSnapshotBouncedByConflict(t *testing.T) {
	p := newChecksProject(t, 1)
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	p.watch(t)
	if s := status(t, p.cfg.Root).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
	got := loadSnapshot(t, p.cfg.Root)
	if got.Bounced != "has conflicts" || got.Mergeable != "CONFLICTING" {
		t.Fatalf("snapshot %+v, want bounced: has conflicts", got)
	}

	// The next submit's review replaces it: the snapshot is the open PR's again.
	resubmit(t, p.cfg.Root)
	p.view(head, "MERGEABLE", "CLEAN", "")
	p.checks(list(check("test", "pass", firstFail)))
	p.watch(t)
	if got := loadSnapshot(t, p.cfg.Root); got.Bounced != "" || review.Status(got).Label != "all green" {
		t.Fatalf("snapshot after resubmit %+v", got)
	}
}

func TestWatcherSnapshotMerged(t *testing.T) {
	p := newChecksProject(t, 0)
	p.viewJSON(`{"state": "MERGED", "headRefOid": "` + head + `", "baseRefName": "main"}`)
	p.watch(t)
	if s := status(t, p.cfg.Root).Status; s != ticket.Done {
		t.Fatalf("status %s", s)
	}
	if got := loadSnapshot(t, p.cfg.Root); got.State != "MERGED" || review.Status(got).Label != "merged" {
		t.Fatalf("snapshot %+v", got)
	}
}

func snapshotsEqual(a, b review.PRSnapshot) bool {
	return a.URL == b.URL && a.State == b.State && a.Head == b.Head && a.Base == b.Base && a.Mergeable == b.Mergeable &&
		a.MergeState == b.MergeState && a.ReviewDecision == b.ReviewDecision && a.AutoMerge == b.AutoMerge &&
		a.Checks.Pending == b.Checks.Pending && a.Checks.Passed == b.Checks.Passed && a.Checks.Failed == b.Checks.Failed &&
		slices.Equal(a.Checks.FailedNames, b.Checks.FailedNames) && a.Rerun == b.Rerun && a.Bounced == b.Bounced &&
		a.CheckedAt.Equal(b.CheckedAt) && a.ChangedAt.Equal(b.ChangedAt)
}

func modTime(t *testing.T, path string) time.Time {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.ModTime()
}

func TestSnapshotSummary(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	s := review.PRSnapshot{URL: prURL, State: review.StateOpen, Mergeable: "MERGEABLE", CheckedAt: now,
		Checks: review.PRChecks{Failed: 1, FailedNames: []string{"test"}}}
	if got := s.Summary(now); got != prURL+" · tests failed: test" {
		t.Errorf("Summary = %q", got)
	}
	if got := s.Summary(now.Add(time.Hour)); got != prURL+" · tests failed: test (stale)" {
		t.Errorf("stale Summary = %q", got)
	}
	s.Bounced = review.StatusTestsFailed
	if got := s.Summary(now.Add(time.Hour)); got != prURL+" · bounced: tests failed" {
		t.Errorf("bounced Summary = %q", got)
	}
}
