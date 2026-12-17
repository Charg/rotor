package merge_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// A commit the worker adds after approval is never pushed unattended: the job holds, logs one stall
// for that tip, and lands nothing.
func TestAutoAcceptHoldsUnapprovedTip(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	before := testutil.Git(t, bare, "rev-parse", "main")
	commitOn(t, cfg.Root, branch, "unreviewed.txt")
	for range 2 {
		if _, err := w.WatchMerge(t.Context(), id1); err != nil {
			t.Fatal(err)
		}
	}
	if got := testutil.Git(t, bare, "rev-parse", "main"); got != before || status(t, cfg.Data).Status != ticket.Merging {
		t.Fatalf("origin moved %v, status %s; want nothing landed", got != before, status(t, cfg.Data).Status)
	}
	if ls := testutil.Git(t, bare, "ls-tree", "--name-only", "main"); strings.Contains(ls, "unreviewed.txt") {
		t.Fatalf("unreviewed file reached origin: %s", ls)
	}
	stalls := autoStalls(t, cfg.Data)
	if len(stalls) != 1 || !strings.Contains(stalls[0].Detail, "isn't the approved commit") {
		t.Fatalf("stalls %+v, want one for the unapproved tip", stalls)
	}
	if a := autoRecord(t, cfg.Data); a.State != "unapproved" {
		t.Fatalf("record %+v", a)
	}
}

// An approving review report at the branch tip lets it land, whatever the graded head says; one at
// an older commit doesn't.
func TestAutoAcceptApprovedReport(t *testing.T) {
	for name, tc := range map[string]struct {
		atTip bool
		want  ticket.Status
	}{
		"approved at the tip": {true, ticket.Done},
		"approved earlier":    {false, ticket.Merging},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _, w, _ := autoProject(t)
			old := testutil.Git(t, cfg.Root, "rev-parse", branch)
			commitOn(t, cfg.Root, branch, "later.txt")
			sha := old
			if tc.atTip {
				sha = testutil.Git(t, cfg.Root, "rev-parse", branch)
			}
			testutil.WriteFile(t, cfg.Data, "state/graded/00001.head", "0000000000000000000000000000000000000000\n")
			testutil.WriteFile(t, cfg.Data, "state/reports/00001.json",
				`{"verdict": "`+review.Approved+`", "sha": "`+sha+`", "reviewers": [], "findings": []}`)
			if _, err := w.WatchMerge(t.Context(), id1); err != nil {
				t.Fatal(err)
			}
			if got := status(t, cfg.Data).Status; got != tc.want {
				t.Fatalf("status %s, want %s", got, tc.want)
			}
		})
	}
}

// A conflict bounce while the pre-push verify runs stops the run (terminal, landing worktree).
func TestAutoAcceptConflictStopsVerify(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	v := &fakeVerifier{}
	w.Verifier = v
	data := cfg.Data
	pushFromClone(t, bare, "remote.txt")
	ctx := t.Context()
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if v.starts != 1 {
		t.Fatalf("starts %d, want a running verify", v.starts)
	}
	pushFromClone(t, bare, "two.txt") // the branch's file: the next build conflicts
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if status(t, data).Status != ticket.InProgress || v.stops != 1 {
		t.Fatalf("status %s, stops %d; want bounced with the verify stopped", status(t, data).Status, v.stops)
	}
	if a := autoRecord(t, data); a.Verify == nil || a.Verify.State != "stopped" {
		t.Fatalf("record %+v", a)
	}
}
