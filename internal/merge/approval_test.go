package merge_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/merge"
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
		"approved at the tip":          {true, ticket.Done},
		"approved earlier":             {false, ticket.Merging},
		"changes requested at the tip": {true, ticket.Merging},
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
				`{"verdict": "`+verdictFor(name)+`", "sha": "`+sha+`", "reviewers": [], "findings": []}`)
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

// A commit the worker makes after the approval check, while the landing fetches, is never pushed:
// the push gate checks the tip the landing was built from.
func TestAutoAcceptCommitDuringFetchHolds(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	hooks := testutil.Git(t, cfg.Root, "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	marker := filepath.Join(t.TempDir(), "fired")
	script := `#!/bin/sh
read -r _ || true
[ "$1" = committed ] || exit 0
[ -e "` + marker + `" ] && exit 0
: > "` + marker + `"
export GIT_INDEX_FILE="` + marker + `.index"
git read-tree ` + branch + `
blob=$(echo sneaky | git hash-object -w --stdin)
git update-index --add --cacheinfo 100644,"$blob",sneaky.txt
c=$(git commit-tree "$(git write-tree)" -p ` + branch + ` -m sneaky)
git update-ref refs/heads/` + branch + ` "$c"
`
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := w.WatchMerge(t.Context(), id1)
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("the hook never fired (%v); WatchMerge: %v", statErr, err)
	}
	if ls := testutil.Git(t, bare, "ls-tree", "--name-only", "main"); strings.Contains(ls, "sneaky.txt") {
		t.Fatalf("unapproved commit reached origin: %s (WatchMerge: %v)", ls, err)
	}
	if status(t, cfg.Data).Status == ticket.Done {
		t.Fatal("job done with an unapproved tip")
	}
	if a := autoRecord(t, cfg.Data); a.State != merge.AutoUnapproved {
		t.Fatalf("record %+v, want unapproved", a)
	}
}

// With no approving report and no graded head, nothing is approved: the job holds.
func TestAutoAcceptNoApprovalHolds(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	if err := os.Remove(filepath.Join(cfg.Data, "state/graded/00001.head")); err != nil {
		t.Fatal(err)
	}
	before := testutil.Git(t, bare, "rev-parse", "main")
	for range 2 {
		if _, err := w.WatchMerge(t.Context(), id1); err != nil {
			t.Fatal(err)
		}
	}
	if testutil.Git(t, bare, "rev-parse", "main") != before || status(t, cfg.Data).Status != ticket.Merging {
		t.Fatal("landed with no approval on record")
	}
	stalls := autoStalls(t, cfg.Data)
	if len(stalls) != 1 || !strings.Contains(stalls[0].Detail, "no approval") {
		t.Fatalf("stalls %+v, want one 'no approval'", stalls)
	}
	if a := autoRecord(t, cfg.Data); a.State != merge.AutoUnapproved {
		t.Fatalf("record %+v", a)
	}
}

// A held pass ends a busy spell: a later busy spell starts its stall clock afresh.
func TestAutoAcceptHeldPassResetsBusyClock(t *testing.T) {
	cfg, _, w, now := autoProject(t)
	ctx := t.Context()
	testutil.WriteFile(t, cfg.Root, ".gitignore", "changed\n") // busy
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, cfg.Root, "checkout", "--", ".gitignore")
	commitOn(t, cfg.Root, branch, "unreviewed.txt") // held: unapproved
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if a := autoRecord(t, cfg.Data); !a.BusySince.IsZero() {
		t.Fatalf("held pass kept BusySince %v", a.BusySince)
	}
	*now = now.Add(2 * cfg.StallAfter)
	approve(t, cfg)
	testutil.WriteFile(t, cfg.Root, ".gitignore", "changed\n") // busy again
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	for _, s := range autoStalls(t, cfg.Data) {
		if !strings.Contains(s.Detail, "approved commit") {
			t.Fatalf("new busy spell stalled at once: %s", s.Detail)
		}
	}
	if a := autoRecord(t, cfg.Data); !a.BusySince.Equal(*now) {
		t.Fatalf("BusySince %v, want the new spell's start %v", a.BusySince, *now)
	}
}

func verdictFor(name string) string {
	if strings.HasPrefix(name, "changes requested") {
		return review.ChangesRequested
	}
	return review.Approved
}
