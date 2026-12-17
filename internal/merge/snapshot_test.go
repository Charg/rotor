package merge_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestStatus(t *testing.T) {
	green := merge.PRChecks{Passed: 4}
	failing := merge.PRChecks{Passed: 3, Failed: 1, FailedNames: []string{"test"}}
	pending := merge.PRChecks{Passed: 3, Pending: 1}
	cancelled := merge.PRChecks{Passed: 3, Failed: 1, Cancelled: 1, FailedNames: []string{"test"}}
	mixed := merge.PRChecks{Passed: 2, Failed: 2, Cancelled: 1, FailedNames: []string{"test", "lint"}}
	open := func(s merge.PRSnapshot) merge.PRSnapshot {
		s.State = merge.StateOpen
		return s
	}
	for _, tc := range []struct {
		name string
		snap merge.PRSnapshot
		want merge.PRStatus
	}{
		{"merged", merge.PRSnapshot{State: merge.StateMerged, Mergeable: "CONFLICTING"},
			merge.PRStatus{Label: "merged", Tone: merge.ToneGood}},
		{"closed", merge.PRSnapshot{State: merge.StateClosed, Checks: failing},
			merge.PRStatus{Label: "closed", Tone: merge.ToneBad}},
		{"conflicting", open(merge.PRSnapshot{Mergeable: "CONFLICTING", MergeState: "DIRTY"}),
			merge.PRStatus{Label: "has conflicts", Tone: merge.ToneBad}},
		{"dirty with failing checks", open(merge.PRSnapshot{Mergeable: "UNKNOWN", MergeState: "DIRTY", Checks: failing}),
			merge.PRStatus{Label: "has conflicts", Tone: merge.ToneBad}},
		{"tests failed", open(merge.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BLOCKED", Checks: failing}),
			merge.PRStatus{Label: "tests failed", Tone: merge.ToneBad, Detail: "test"}},
		{"rerunning", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: failing, Rerun: true}),
			merge.PRStatus{Label: "rerunning tests", Tone: merge.ToneWorking, Detail: "test"}},
		{"cancelled, rerunning", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: cancelled, CancelledReruns: 2}),
			merge.PRStatus{Label: "checks cancelled, rerunning (2/3)", Tone: merge.ToneWorking, Detail: "test"}},
		{"cancelled rerun pending", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: pending, CancelledReruns: 1}),
			merge.PRStatus{Label: "checks cancelled, rerunning (1/3)", Tone: merge.ToneWorking}},
		{"cancelled rerun passed", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: green, CancelledReruns: 1}),
			merge.PRStatus{Label: "all green", Tone: merge.ToneGood}},
		{"cancelled, given up", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: cancelled}),
			merge.PRStatus{Label: "checks cancelled", Tone: merge.ToneBad, Detail: "test"}},
		{"failed beside cancelled", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: mixed, CancelledReruns: 1}),
			merge.PRStatus{Label: "tests failed", Tone: merge.ToneBad, Detail: "test, lint"}},
		{"running", open(merge.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BEHIND", Checks: pending}),
			merge.PRStatus{Label: "running tests", Tone: merge.ToneWorking}},
		{"behind", open(merge.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "BEHIND", Checks: green,
			ReviewDecision: "REVIEW_REQUIRED"}),
			merge.PRStatus{Label: "behind base", Tone: merge.ToneWorking}},
		{"changes requested", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: green, ReviewDecision: "CHANGES_REQUESTED"}),
			merge.PRStatus{Label: "changes requested", Tone: merge.ToneBad}},
		{"waiting for review", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: green, ReviewDecision: "REVIEW_REQUIRED"}),
			merge.PRStatus{Label: "waiting for review", Tone: merge.ToneWaiting}},
		{"all green", open(merge.PRSnapshot{Mergeable: "MERGEABLE", MergeState: "CLEAN", Checks: green, ReviewDecision: "APPROVED"}),
			merge.PRStatus{Label: "all green", Tone: merge.ToneGood}},
		{"all green auto-merge", open(merge.PRSnapshot{Mergeable: "MERGEABLE", Checks: green, AutoMerge: true}),
			merge.PRStatus{Label: "all green · auto-merge on", Tone: merge.ToneGood}},
		{"unknown", open(merge.PRSnapshot{Mergeable: "UNKNOWN", Checks: green}),
			merge.PRStatus{Label: "checking", Tone: merge.ToneWorking}},
		{"nothing known", open(merge.PRSnapshot{}),
			merge.PRStatus{Label: "checking", Tone: merge.ToneWorking}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := merge.Status(tc.snap); got != tc.want {
				t.Fatalf("Status = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPRStatusText(t *testing.T) {
	s := merge.PRStatus{Label: "tests failed", Detail: "test, lint"}
	if got := s.Text(); got != "tests failed: test, lint" {
		t.Fatalf("Text = %q", got)
	}
}

func TestSnapshotStaleAndNumber(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	s := merge.PRSnapshot{URL: "https://github.com/o/r/pull/33", CheckedAt: now.Add(-merge.StaleAfter)}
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
	s := merge.PRSnapshot{URL: prURL, State: merge.StateOpen, Checks: merge.PRChecks{Pending: 1}}
	if wrote, err := merge.SavePRSnapshot(root, id1, s, t0); err != nil || !wrote {
		t.Fatalf("first save: wrote %v, %v", wrote, err)
	}
	// Same again, soon after: not written.
	if wrote, err := merge.SavePRSnapshot(root, id1, s, t0.Add(10*time.Second)); err != nil || wrote {
		t.Fatalf("unchanged save: wrote %v, %v", wrote, err)
	}
	// Same again, a refresh interval later: checked_at moves, changed_at doesn't.
	t1 := t0.Add(merge.SnapshotRefresh)
	if wrote, err := merge.SavePRSnapshot(root, id1, s, t1); err != nil || !wrote {
		t.Fatalf("refresh: wrote %v, %v", wrote, err)
	}
	got := loadSnapshot(t, root)
	if !got.CheckedAt.Equal(t1) || !got.ChangedAt.Equal(t0) {
		t.Fatalf("checked %s changed %s, want %s and %s", got.CheckedAt, got.ChangedAt, t1, t0)
	}
	// A changed input moves both.
	s.Checks = merge.PRChecks{Passed: 1}
	t2 := t1.Add(5 * time.Second)
	if wrote, err := merge.SavePRSnapshot(root, id1, s, t2); err != nil || !wrote {
		t.Fatalf("changed: wrote %v, %v", wrote, err)
	}
	if got := loadSnapshot(t, root); !got.CheckedAt.Equal(t2) || !got.ChangedAt.Equal(t2) {
		t.Fatalf("checked %s changed %s, want both %s", got.CheckedAt, got.ChangedAt, t2)
	}
	if snaps := merge.LoadPRSnapshots(root); len(snaps) != 1 || snaps[id1.Job].Checks.Passed != 1 {
		t.Fatalf("LoadPRSnapshots = %+v", snaps)
	}
	if err := merge.RemovePRSnapshot(root, id1); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := merge.LoadPRSnapshot(root, id1); ok || err != nil {
		t.Fatalf("after remove: ok %v, %v", ok, err)
	}
	if err := merge.RemovePRSnapshot(root, id1); err != nil {
		t.Fatalf("removing twice: %v", err)
	}
}

func loadSnapshot(t *testing.T, root string) merge.PRSnapshot {
	t.Helper()
	s, ok, err := merge.LoadPRSnapshot(root, id1)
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
	got := loadSnapshot(t, p.cfg.Data)
	want := merge.PRSnapshot{
		URL: prURL, State: "OPEN", Head: head, Base: "main", Mergeable: "MERGEABLE", MergeState: "BLOCKED",
		ReviewDecision: "REVIEW_REQUIRED", AutoMerge: true, Checks: merge.PRChecks{Pending: 1, Passed: 2},
		CheckedAt: p.now, ChangedAt: p.now,
	}
	if !snapshotsEqual(got, want) {
		t.Fatalf("snapshot\n got %+v\nwant %+v", got, want)
	}
	if s := merge.Status(got); s.Label != "running tests" {
		t.Fatalf("status %+v", s)
	}

	// An unchanged pass doesn't rewrite the file.
	path := merge.PRSnapshotPath(p.cfg.Data, id1)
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
	got = loadSnapshot(t, p.cfg.Data)
	if !got.ChangedAt.Equal(p.now) || got.Checks.Passed != 3 || got.Checks.Pending != 0 {
		t.Fatalf("after checks pass: %+v", got)
	}
	if s := merge.Status(got); s.Label != "waiting for review" {
		t.Fatalf("status %+v", s)
	}
}

func TestWatcherSnapshotRerun(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "fail", firstFail), check("lint", "pass", firstFail)))
	p.watch(t)
	got := loadSnapshot(t, p.cfg.Data)
	if !got.Rerun || got.Checks.Failed != 1 || !slices.Equal(got.Checks.FailedNames, []string{"test"}) {
		t.Fatalf("snapshot %+v", got)
	}
	if s := merge.Status(got); s.Label != "rerunning tests" || s.Detail != "test" {
		t.Fatalf("status %+v", s)
	}
}

func TestWatcherSnapshotBouncedByChecks(t *testing.T) {
	p := newChecksProject(t, 1)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	if s := status(t, p.cfg.Data).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
	if got := loadSnapshot(t, p.cfg.Data); got.Bounced != "tests failed" || got.URL != prURL {
		t.Fatalf("snapshot %+v, want bounced: tests failed", got)
	}
}

func TestWatcherSnapshotBouncedByConflict(t *testing.T) {
	p := newChecksProject(t, 1)
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	p.watch(t)
	if s := status(t, p.cfg.Data).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
	got := loadSnapshot(t, p.cfg.Data)
	if got.Bounced != "has conflicts" || got.Mergeable != "CONFLICTING" {
		t.Fatalf("snapshot %+v, want bounced: has conflicts", got)
	}

	// The next submit's review replaces it: the snapshot is the open PR's again.
	resubmit(t, p.cfg.Data)
	p.view(head, "MERGEABLE", "CLEAN", "")
	p.checks(list(check("test", "pass", firstFail)))
	p.watch(t)
	if got := loadSnapshot(t, p.cfg.Data); got.Bounced != "" || merge.Status(got).Label != "all green" {
		t.Fatalf("snapshot after resubmit %+v", got)
	}
}

func TestWatcherSnapshotMerged(t *testing.T) {
	p := newChecksProject(t, 0)
	p.viewJSON(`{"state": "MERGED", "headRefOid": "` + head + `", "baseRefName": "main"}`)
	p.watch(t)
	if s := status(t, p.cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s", s)
	}
	if got := loadSnapshot(t, p.cfg.Data); got.State != "MERGED" || merge.Status(got).Label != "merged" {
		t.Fatalf("snapshot %+v", got)
	}
}

func snapshotsEqual(a, b merge.PRSnapshot) bool {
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
	s := merge.PRSnapshot{URL: prURL, State: merge.StateOpen, Mergeable: "MERGEABLE", CheckedAt: now,
		Checks: merge.PRChecks{Failed: 1, FailedNames: []string{"test"}}}
	if got := s.Summary(now); got != prURL+" · tests failed: test" {
		t.Errorf("Summary = %q", got)
	}
	if got := s.Summary(now.Add(time.Hour)); got != prURL+" · tests failed: test (stale)" {
		t.Errorf("stale Summary = %q", got)
	}
	s.Bounced = merge.StatusTestsFailed
	if got := s.Summary(now.Add(time.Hour)); got != prURL+" · bounced: tests failed" {
		t.Errorf("bounced Summary = %q", got)
	}
}

func TestAutoStatus(t *testing.T) {
	for _, tc := range []struct {
		a    *merge.AutoLand
		text string
		tone merge.Tone
	}{
		{nil, "auto-landing", merge.ToneWorking},
		{&merge.AutoLand{State: merge.AutoLanding}, "auto-landing", merge.ToneWorking},
		{&merge.AutoLand{State: merge.AutoBusy, Detail: "dirty"}, "waiting: checkout busy", merge.ToneWaiting},
		{&merge.AutoLand{State: merge.AutoVerifying}, "verifying", merge.ToneWorking},
		{&merge.AutoLand{State: merge.AutoVerifying, Verify: &merge.LandingVerify{State: merge.VerifyLost}}, "verifying: ended without a verdict", merge.ToneBad},
		{&merge.AutoLand{State: merge.AutoRetrying}, "retrying push", merge.ToneWorking},
		{&merge.AutoLand{State: merge.AutoPushFailed, Detail: "hook said no\nsecond line"}, "push failed: hook said no", merge.ToneBad},
	} {
		if st := merge.AutoStatus(tc.a); st.Text() != tc.text || st.Tone != tc.tone {
			t.Errorf("AutoStatus(%+v) = %q %s, want %q %s", tc.a, st.Text(), st.Tone, tc.text, tc.tone)
		}
	}
}

// The watcher's records load by serial; one with no auto-accept, and a verify verdict beside them,
// are left out.
func TestLoadAutoLands(t *testing.T) {
	cfg, _, w, _ := autoProject(t)
	testutil.Git(t, cfg.Root, "checkout", "-q", "-b", "side") // busy: the record gets an auto state
	if _, err := w.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, cfg.Data, "state/merge/00002-00.json", "{\"updated\": \"abc\"}\n")
	testutil.WriteFile(t, cfg.Data, "state/merge/00001-00.verify-abc.json", "{}\n")
	got := merge.LoadAutoLands(cfg.Data)
	if len(got) != 1 || got[1].State != merge.AutoBusy {
		t.Fatalf("LoadAutoLands = %+v", got)
	}
}
