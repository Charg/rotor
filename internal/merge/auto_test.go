package merge_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// autoProject is pushProject under local_accept auto, with a watcher on a clock it returns.
func autoProject(t *testing.T) (config.Config, string, *merge.Watcher, *time.Time) {
	t.Helper()
	cfg, bare := pushProject(t)
	cfg.LocalAccept = config.AcceptAuto
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	w := &merge.Watcher{Config: cfg, Git: gitx.Git{}, Now: func() time.Time { return now }}
	approve(t, cfg)
	return cfg, bare, w, &now
}

// approve records job 00001's branch tip as graded satisfied, so auto-accept may land it.
func approve(t *testing.T, cfg config.Config) {
	t.Helper()
	tip := testutil.Git(t, cfg.Root, "rev-parse", "rotor/00001-feat")
	testutil.WriteFile(t, cfg.Data, "state/graded/00001.head", tip+"\n")
}

// autoStalls are job 00001's logged stalls.
func autoStalls(t *testing.T, data string) []events.Event {
	t.Helper()
	evs, err := events.Read(data)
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

// autoRecord is job 00001's auto-accept progress.
func autoRecord(t *testing.T, data string) merge.AutoLand {
	t.Helper()
	rec, err := merge.LoadMergeRecord(data, id1)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Auto == nil {
		return merge.AutoLand{}
	}
	return *rec.Auto
}

func TestAutoAcceptLands(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	if _, err := w.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
	if got := testutil.Git(t, bare, "rev-parse", "main"); got != head {
		t.Fatalf("origin's main at %s, local main at %s", got, head)
	}
	if msg := testutil.Git(t, cfg.Root, "log", "-1", "--format=%B"); !strings.HasSuffix(msg, "Rotor-Job: 00001") {
		t.Fatalf("main's tip isn't the squash: %q", msg)
	}
}

// Under human accept the watcher only says the job waits.
func TestAutoAcceptOffOnlyNotifies(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	w.Config.LocalAccept = config.AcceptHuman
	before := testutil.Git(t, bare, "rev-parse", "main")
	detail, err := w.WatchMerge(t.Context(), id1)
	if err != nil || !strings.Contains(detail, merge.AwaitingLocal) {
		t.Fatalf("WatchMerge = %q, %v", detail, err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging || testutil.Git(t, bare, "rev-parse", "main") != before {
		t.Fatalf("status %s, or origin moved", s)
	}
}

func TestAutoAcceptBusyCheckoutWaitsThenStalls(t *testing.T) {
	for name, busy := range map[string]func(t *testing.T, root string){
		"dirty": func(t *testing.T, root string) { testutil.WriteFile(t, root, ".gitignore", "changed\n") },
		"other branch": func(t *testing.T, root string) {
			testutil.Git(t, root, "checkout", "-q", "-b", "side")
		},
		"detached": func(t *testing.T, root string) { testutil.Git(t, root, "checkout", "-q", "--detach") },
		"base ahead": func(t *testing.T, root string) {
			testutil.Git(t, root, "commit", "-q", "--allow-empty", "-m", "not pushed")
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, bare, w, now := autoProject(t)
			ctx := t.Context()
			busy(t, cfg.Root)
			before := testutil.Git(t, bare, "rev-parse", "main")

			detail, err := w.WatchMerge(ctx, id1)
			if err != nil || !strings.Contains(detail, "auto-accept waits for the main checkout") {
				t.Fatalf("first pass = %q, %v", detail, err)
			}
			if a := autoRecord(t, cfg.Data); a.State != merge.AutoBusy || !a.BusySince.Equal(*now) || a.Detail == "" {
				t.Fatalf("record %+v", a)
			}
			*now = now.Add(time.Hour)
			if detail, err := w.WatchMerge(ctx, id1); err != nil || detail != "" {
				t.Fatalf("second pass = %q, %v; want the wait logged once", detail, err)
			}
			if n := len(autoStalls(t, cfg.Data)); n != 0 {
				t.Fatalf("%d stalls before stall_after", n)
			}
			*now = now.Add(cfg.StallAfter)
			for range 3 {
				if _, err := w.WatchMerge(ctx, id1); err != nil {
					t.Fatal(err)
				}
			}
			got := autoStalls(t, cfg.Data)
			if len(got) != 1 || !strings.Contains(got[0].Detail, "auto-accept of "+branch) || got[0].From != string(ticket.Merging) ||
				got[0].To != string(ticket.Merging) {
				t.Fatalf("stalls %+v, want one merging update", got)
			}
			if s := status(t, cfg.Data).Status; s != ticket.Merging || testutil.Git(t, bare, "rev-parse", "main") != before {
				t.Fatalf("status %s, or origin moved", s)
			}
		})
	}
}

// Once the checkout is free again the job lands, and the stall clock stops.
func TestAutoAcceptLandsOnceCheckoutFree(t *testing.T) {
	cfg, _, w, _ := autoProject(t)
	ctx := t.Context()
	testutil.Git(t, cfg.Root, "checkout", "-q", "-b", "side")
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, cfg.Root, "checkout", "-q", "main")
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if a := autoRecord(t, cfg.Data); !a.BusySince.IsZero() {
		t.Fatalf("stall clock still running: %+v", a)
	}
}

func TestAutoAcceptRemoteMovedRetries(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	ctx := t.Context()
	moving := *w
	moving.Git = movingGit(t, bare)
	detail, err := moving.WatchMerge(ctx, id1)
	if err != nil || !strings.Contains(detail, "retrying") {
		t.Fatalf("WatchMerge = %q, %v", detail, err)
	}
	if a := autoRecord(t, cfg.Data); a.State != merge.AutoRetrying {
		t.Fatalf("record %+v", a)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging || len(autoStalls(t, cfg.Data)) != 0 {
		t.Fatalf("status %s, stalls %v", s, autoStalls(t, cfg.Data))
	}
	// The retry builds on the moved base, so the target is verified first.
	v := &fakeVerifier{}
	w.Verifier = v
	if detail, err := w.WatchMerge(ctx, id1); err != nil || !strings.Contains(detail, "verifying") {
		t.Fatalf("retry = %q, %v", detail, err)
	}
	v.finish(t, satisfied)
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if files := testutil.Git(t, bare, "ls-tree", "--name-only", "main"); !strings.Contains(files, "moved.txt") || !strings.Contains(files, "two.txt") {
		t.Fatalf("origin's main has %q", files)
	}
}

func TestAutoAcceptPushRefusedStallsOncePerTarget(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	ctx := t.Context()
	hook := filepath.Join(bare, "hooks", "pre-receive")
	counter := filepath.Join(t.TempDir(), "pushes")
	testutil.WriteFile(t, bare, filepath.Join("hooks", "pre-receive"),
		"#!/bin/sh\necho x >> '"+counter+"'\necho 'main is frozen' >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := w.WatchMerge(ctx, id1); err != nil {
			t.Fatal(err)
		}
	}
	got := autoStalls(t, cfg.Data)
	if len(got) != 1 || !strings.Contains(got[0].Detail, "main is frozen") {
		t.Fatalf("stalls %+v, want one with git's error", got)
	}
	if b, _ := os.ReadFile(counter); strings.Count(string(b), "x") != 1 {
		t.Fatalf("%d pushes, want 1: the same target isn't pushed again", strings.Count(string(b), "x"))
	}
	a := autoRecord(t, cfg.Data)
	if a.State != merge.AutoPushFailed || !strings.Contains(a.Detail, "main is frozen") || a.PushFailed == "" {
		t.Fatalf("record %+v", a)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want merging", s)
	}

	// The branch moves on: a new target, pushed (and refused) again, a new stall.
	commitOn(t, cfg.Root, branch, "four.txt")
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if n := len(autoStalls(t, cfg.Data)); n != 2 {
		t.Fatalf("%d stalls after a new target, want 2", n)
	}

	// A person's accept still pushes it, refused or not.
	if _, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false); err == nil || !strings.Contains(err.Error(), "main is frozen") {
		t.Fatalf("MergeLocal = %v", err)
	}
}

// A restart after the push landed but before the checkout moved finishes without pushing twice.
func TestAutoAcceptRestartMidLanding(t *testing.T) {
	cfg, bare, w, _ := autoProject(t)
	ctx := t.Context()
	testutil.WriteFile(t, cfg.Root, "two.txt", "in the way\n") // stops the checkout's fast-forward
	if _, err := w.WatchMerge(ctx, id1); err == nil {
		t.Fatal("WatchMerge over an untracked file: want an error")
	}
	pushed := testutil.Git(t, bare, "rev-parse", "main")
	if rec, err := merge.LoadMergeRecord(cfg.Data, id1); err != nil || rec.Landing == nil || rec.Landing.Target != pushed {
		t.Fatalf("record %+v (%v), origin at %s", rec, err, pushed)
	}
	if err := os.Remove(filepath.Join(cfg.Root, "two.txt")); err != nil {
		t.Fatal(err)
	}
	fresh := &merge.Watcher{Config: w.Config, Git: gitx.Git{}, Now: w.Now} // as after a restart
	if _, err := fresh.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if got := testutil.Git(t, bare, "rev-parse", "main"); got != pushed {
		t.Fatalf("origin at %s, want only the first push %s", got, pushed)
	}
	if head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); head != pushed {
		t.Fatalf("local main at %s, want %s", head, pushed)
	}
}

// A conflict sends the job back to its worker in the same pass.
func TestAutoAcceptConflictBounces(t *testing.T) {
	cfg, _, w, _ := autoProject(t)
	testutil.WriteFile(t, cfg.Root, "work.txt", "main's own\n")
	testutil.Git(t, cfg.Root, "add", "work.txt")
	testutil.Git(t, cfg.Root, "commit", "-q", "-m", "main's work")
	testutil.Git(t, cfg.Root, "push", "-q", "origin", "main")
	if _, err := w.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.InProgress {
		t.Fatalf("status %s, want in-progress", s)
	}
}
