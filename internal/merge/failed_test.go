package merge_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const prLine = "pr: \"" + prURL + "\""

// failedPR is failed job 00001 with a recorded PR that gh reports in state, and the clock its
// watcher reads.
func failedPR(t *testing.T, state string, extra ...string) (config.Config, *fakeGH, *time.Time) {
	t.Helper()
	cfg := project(t, config.MergePR, ticket.Failed, append([]string{prLine}, extra...)...)
	now := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)
	return cfg, &fakeGH{replies: map[string]ghReply{
		viewState: prAt(state, testutil.Git(t, cfg.Root, "rev-parse", branch)),
	}}, &now
}

const viewState = "pr view " + prURL + " --json state"

// prAt is gh's reply for a PR in state at head.
func prAt(state, head string) ghReply {
	return ghReply{out: "{\"state\": \"" + state + "\", \"headRefOid\": \"" + head + "\"}"}
}

// A failed job whose PR was merged by hand is done, whatever its kind of change.
func TestWatchFailedMerged(t *testing.T) {
	for _, extra := range []string{"kind: feature", "kind: bug", "kind: chore"} {
		t.Run(extra, func(t *testing.T) {
			cfg, gh, now := failedPR(t, "MERGED", extra)
			if detail, err := watcherAt(cfg, gh, now).WatchFailed(t.Context(), id1); err != nil || detail != "" {
				t.Fatalf("WatchFailed = %q, %v", detail, err)
			}
			if s := status(t, cfg.Data).Status; s != ticket.Done {
				t.Fatalf("status %s, want done", s)
			}
			ev := lastEvent(t, cfg.Data)
			if ev.From != "failed" || ev.To != "done" || ev.Actor != string(ticket.Rotor) || ev.Detail != "PR merged outside rotor: "+prURL {
				t.Fatalf("event %+v", ev)
			}
			if snap, ok, err := merge.LoadPRSnapshot(cfg.Data, id1); err != nil || !ok || snap.State != merge.StateMerged || snap.URL != prURL {
				t.Fatalf("snapshot %+v, %v, %v", snap, ok, err)
			}
		})
	}
}

// An open or closed PR leaves the job failed. It is read again only FailedCheckEvery later, and a
// PR merged by then is noticed.
func TestWatchFailedSpacesChecks(t *testing.T) {
	for _, state := range []string{"OPEN", "CLOSED"} {
		t.Run(state, func(t *testing.T) {
			cfg, gh, now := failedPR(t, state)
			w := watcherAt(cfg, gh, now)
			check := func(calls int) {
				t.Helper()
				if detail, err := w.WatchFailed(t.Context(), id1); err != nil || detail != "" {
					t.Fatalf("WatchFailed = %q, %v", detail, err)
				}
				if n := len(gh.calls); n != calls {
					t.Fatalf("gh ran %d times, want %d: %v", n, calls, gh.calls)
				}
			}
			record := func() string {
				t.Helper()
				b, err := os.ReadFile(merge.FailedRecordPath(cfg.Data, id1))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if !merge.FailedCheckDue(cfg.Data, status(t, cfg.Data), *now) {
				t.Fatal("a job never checked isn't due")
			}
			check(1)
			first, start := record(), *now

			*now = start.Add(merge.FailedCheckEvery - time.Second)
			if merge.FailedCheckDue(cfg.Data, status(t, cfg.Data), *now) {
				t.Fatal("due within the interval")
			}
			check(1)
			if got := record(); got != first {
				t.Fatalf("record rewritten within the interval: %s, was %s", got, first)
			}

			*now = start.Add(merge.FailedCheckEvery)
			check(2)
			want := strings.Replace(first, start.Format(time.RFC3339), now.Format(time.RFC3339), 1)
			if got := record(); got != want {
				t.Fatalf("record %s, want only its check time moved: %s", got, want)
			}
			if s := status(t, cfg.Data).Status; s != ticket.Failed {
				t.Fatalf("status %s, want failed", s)
			}
			if evs, err := events.Read(cfg.Data); err != nil || len(evs) != 0 {
				t.Fatalf("events %+v, %v; want none", evs, err)
			}

			gh.replies[viewState] = prAt("MERGED", testutil.Git(t, cfg.Root, "rev-parse", branch))
			*now = now.Add(merge.FailedCheckEvery)
			check(3)
			if s := status(t, cfg.Data).Status; s != ticket.Done {
				t.Fatalf("status %s, want done", s)
			}
		})
	}
}

// A gh failure is reported, and spaces the next try like any check. The same one again is not
// reported twice; another one is.
func TestWatchFailedGHFailure(t *testing.T) {
	cfg, gh, now := failedPR(t, "")
	gh.replies[viewState] = ghReply{err: errors.New("gh: network down")}
	w := watcherAt(cfg, gh, now)
	if _, err := w.WatchFailed(t.Context(), id1); err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("WatchFailed = %v", err)
	}
	if _, err := w.WatchFailed(t.Context(), id1); err != nil || len(gh.calls) != 1 {
		t.Fatalf("retried at once: %v, %v", err, gh.calls)
	}
	*now = now.Add(merge.FailedCheckEvery)
	if _, err := w.WatchFailed(t.Context(), id1); err != nil || len(gh.calls) != 2 {
		t.Fatalf("after the interval: %v, %v; want a quiet retry", err, gh.calls)
	}
	gh.replies[viewState] = ghReply{err: errors.New("gh: logged out")}
	*now = now.Add(merge.FailedCheckEvery)
	if _, err := w.WatchFailed(t.Context(), id1); err == nil || !strings.Contains(err.Error(), "logged out") {
		t.Fatalf("another failure: %v, want it reported", err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Failed {
		t.Fatalf("status %s, want failed", s)
	}
}

// A PR state rotor doesn't know is an error, not a quiet no-op.
func TestWatchFailedUnknownState(t *testing.T) {
	cfg, gh, now := failedPR(t, "WEIRD")
	if _, err := watcherAt(cfg, gh, now).WatchFailed(t.Context(), id1); err == nil || !strings.Contains(err.Error(), "unknown state \"WEIRD\"") {
		t.Fatalf("WatchFailed = %v, want an unknown state", err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Failed {
		t.Fatalf("status %s, want failed", s)
	}
}

// Commits the merged PR never had are kept on a backup branch when the job moves to done, also when
// an earlier backup has the name or git can't tell. A PR head that contains the branch, fetched when
// only the remote has it, needs no backup, nor does a job whose branch is gone.
func TestWatchFailedKeepsCommits(t *testing.T) {
	const backup = "rotor/backup/00001"
	for _, tc := range []struct {
		name string
		// setup returns the PR's head and the backup branch wanted, "" for none.
		setup func(t *testing.T, cfg config.Config) (head, want string)
	}{
		{"commits after the PR", func(t *testing.T, cfg config.Config) (string, string) {
			head := testutil.Git(t, cfg.Root, "rev-parse", branch)
			commitOn(t, cfg.Root, branch, "retry.txt")
			return head, backup
		}},
		{"backup name taken", func(t *testing.T, cfg config.Config) (string, string) {
			head := testutil.Git(t, cfg.Root, "rev-parse", branch)
			commitOn(t, cfg.Root, branch, "retry.txt")
			testutil.Git(t, cfg.Root, "branch", backup, "main")
			return head, backup + "-" + testutil.Git(t, cfg.Root, "rev-parse", branch)[:7]
		}},
		{"backed up by an earlier try", func(t *testing.T, cfg config.Config) (string, string) {
			head := testutil.Git(t, cfg.Root, "rev-parse", branch)
			commitOn(t, cfg.Root, branch, "retry.txt")
			testutil.Git(t, cfg.Root, "branch", backup, branch)
			return head, backup
		}},
		{"unknown head", func(*testing.T, config.Config) (string, string) {
			return "0123456789012345678901234567890123456789", backup
		}},
		{"no head reported", func(*testing.T, config.Config) (string, string) { return "", backup }},
		{"head only on the remote", func(t *testing.T, cfg config.Config) (string, string) {
			bare := withRemote(t, cfg.Root)
			clone := t.TempDir()
			testutil.Git(t, cfg.Root, "push", "-q", "origin", branch)
			testutil.Git(t, clone, "clone", "-q", bare, "c")
			clone += "/c"
			testutil.Git(t, clone, "checkout", "-q", branch)
			testutil.Git(t, clone, "commit", "-q", "--allow-empty", "-m", "update branch")
			testutil.Git(t, clone, "push", "-q", "origin", branch)
			return testutil.Git(t, clone, "rev-parse", "HEAD"), ""
		}},
		{"branch gone", func(t *testing.T, cfg config.Config) (string, string) {
			testutil.Git(t, cfg.Root, "branch", "-D", branch)
			return "h1", ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, gh, now := failedPR(t, "MERGED")
			head, want := tc.setup(t, cfg)
			gh.replies[viewState] = prAt("MERGED", head)
			if detail, err := watcherAt(cfg, gh, now).WatchFailed(t.Context(), id1); err != nil || detail != "" {
				t.Fatalf("WatchFailed = %q, %v", detail, err)
			}
			if s := status(t, cfg.Data).Status; s != ticket.Done {
				t.Fatalf("status %s, want done", s)
			}
			detail := "PR merged outside rotor: " + prURL
			if want != "" {
				detail += "; the branch's commits the PR lacks are kept on " + want
				if got, tip := testutil.Git(t, cfg.Root, "rev-parse", want), testutil.Git(t, cfg.Root, "rev-parse", branch); got != tip {
					t.Errorf("%s at %s, want the branch tip %s", want, got, tip)
				}
			} else if got := testutil.Git(t, cfg.Root, "branch", "--list", "rotor/backup/*"); got != "" {
				t.Errorf("needless backup %s", got)
			}
			if ev := lastEvent(t, cfg.Data); ev.Detail != detail {
				t.Errorf("event %q, want %q", ev.Detail, detail)
			}
		})
	}
}

// A worktree with uncommitted changes keeps the job failed, said once; with the changes committed
// the job moves on, its new commit kept.
func TestWatchFailedDirtyWorktree(t *testing.T) {
	wt := t.TempDir() + "/00001"
	cfg, gh, now := failedPR(t, "MERGED", "worktree: \""+wt+"\"")
	testutil.Git(t, cfg.Root, "worktree", "add", "-q", wt, branch)
	testutil.WriteFile(t, wt, "wip.txt", "wip\n")
	w := watcherAt(cfg, gh, now)
	detail, err := w.WatchFailed(t.Context(), id1)
	if err != nil || !strings.Contains(detail, prURL) || !strings.Contains(detail, wt+" has uncommitted changes") {
		t.Fatalf("WatchFailed = %q, %v; want why the job stays failed", detail, err)
	}
	*now = now.Add(merge.FailedCheckEvery)
	if detail, err := w.WatchFailed(t.Context(), id1); err != nil || detail != "" {
		t.Fatalf("second WatchFailed = %q, %v; want quiet", detail, err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Failed {
		t.Fatalf("status %s, want failed", s)
	}
	testutil.Git(t, wt, "add", "wip.txt")
	testutil.Git(t, wt, "commit", "-q", "-m", "wip")
	*now = now.Add(merge.FailedCheckEvery)
	if detail, err := w.WatchFailed(t.Context(), id1); err != nil || detail != "" {
		t.Fatalf("WatchFailed once committed = %q, %v", detail, err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if got := testutil.Git(t, cfg.Root, "show", "rotor/backup/00001:wip.txt"); got != "wip" {
		t.Fatalf("backup's wip.txt = %q", got)
	}
}

// A worktree whose directory is gone has nothing to lose.
func TestWatchFailedWorktreeDirGone(t *testing.T) {
	wt := t.TempDir() + "/00001"
	cfg, gh, now := failedPR(t, "MERGED", "worktree: \""+wt+"\"")
	testutil.Git(t, cfg.Root, "worktree", "add", "-q", wt, branch)
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	if detail, err := watcherAt(cfg, gh, now).WatchFailed(t.Context(), id1); err != nil || detail != "" {
		t.Fatalf("WatchFailed = %q, %v", detail, err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
}

// A new PR isn't held back by the check of the one before it, nor by a record that can't be read.
func TestFailedCheckRecordOfAnotherPR(t *testing.T) {
	cfg, gh, now := failedPR(t, "OPEN")
	if _, err := watcherAt(cfg, gh, now).WatchFailed(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	f := status(t, cfg.Data)
	f.PR = "https://github.com/o/r/pull/8"
	if !merge.FailedCheckDue(cfg.Data, f, *now) {
		t.Error("another PR's record holds the check")
	}
	if err := os.WriteFile(merge.FailedRecordPath(cfg.Data, id1), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !merge.FailedCheckDue(cfg.Data, status(t, cfg.Data), *now) {
		t.Error("an unreadable record holds the check")
	}
}

// Nothing to check: no gh call and no move.
func TestWatchFailedNothingToCheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status ticket.Status
		extra  []string
	}{
		{"no pr", ticket.Failed, nil},
		{"merging", ticket.Merging, []string{prLine}},
		{"ready", ticket.Ready, []string{prLine}},
		{"done", ticket.Done, []string{prLine}},
		{"spike", ticket.Failed, []string{prLine, "kind: spike"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := project(t, config.MergePR, tc.status, tc.extra...)
			gh := &fakeGH{}
			if merge.FailedCheckDue(cfg.Data, status(t, cfg.Data), time.Now()) {
				t.Error("check due")
			}
			if detail, err := watcher(cfg, gh).WatchFailed(t.Context(), id1); err != nil || detail != "" {
				t.Errorf("WatchFailed = %q, %v", detail, err)
			}
			if s := status(t, cfg.Data).Status; s != tc.status || len(gh.calls) != 0 {
				t.Errorf("status %s, gh %v", s, gh.calls)
			}
		})
	}
	cfg, gh, now := failedPR(t, "MERGED")
	if _, err := watcherAt(cfg, gh, now).WatchFailed(t.Context(), ticket.ID{Job: 1, Number: 1}); err == nil || !strings.Contains(err.Error(), "00001/01 is a ticket") {
		t.Errorf("ticket ID: %v, want a refusal", err)
	}
	if len(gh.calls) != 0 {
		t.Errorf("ran gh for a ticket: %v", gh.calls)
	}
}
