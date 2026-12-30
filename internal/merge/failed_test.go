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
		"pr view " + prURL + " --json state": {out: "{\"state\": \"" + state + "\", \"headRefOid\": \"h1\"}"},
	}}, &now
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

			gh.replies["pr view "+prURL+" --json state"] = ghReply{out: "{\"state\": \"MERGED\"}"}
			*now = now.Add(merge.FailedCheckEvery)
			check(3)
			if s := status(t, cfg.Data).Status; s != ticket.Done {
				t.Fatalf("status %s, want done", s)
			}
		})
	}
}

// A gh failure is reported, and spaces the next try like any check.
func TestWatchFailedGHFailure(t *testing.T) {
	cfg, gh, now := failedPR(t, "")
	gh.replies["pr view "+prURL+" --json state"] = ghReply{err: errors.New("gh: network down")}
	w := watcherAt(cfg, gh, now)
	if _, err := w.WatchFailed(t.Context(), id1); err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("WatchFailed = %v", err)
	}
	if _, err := w.WatchFailed(t.Context(), id1); err != nil || len(gh.calls) != 1 {
		t.Fatalf("retried at once: %v, %v", err, gh.calls)
	}
	*now = now.Add(merge.FailedCheckEvery)
	if _, err := w.WatchFailed(t.Context(), id1); err == nil || len(gh.calls) != 2 {
		t.Fatalf("not retried after the interval: %v, %v", err, gh.calls)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Failed {
		t.Fatalf("status %s, want failed", s)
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
