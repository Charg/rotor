package merge_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestMergeLocalFastForward(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	ctx := t.Context()
	g := gitx.Git{}
	tip := testutil.Git(t, cfg.Root, "rev-parse", branch)

	m, err := merge.PrepareLocal(ctx, g, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !m.FastForward || m.Merged || m.Branch != branch || m.Into != "main" {
		t.Fatalf("PrepareLocal = %+v, want a fast-forward of %s into main", m, branch)
	}
	if !strings.Contains(m.Prompt(), "fast-forward main") {
		t.Fatalf("Prompt = %q", m.Prompt())
	}
	res, err := merge.MergeLocal(ctx, g, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); head != tip || res.Commit != tip {
		t.Fatalf("main at %s (result %s), want the branch tip %s", head, res.Commit, tip)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if ev := lastEvent(t, cfg.Data); ev.Ticket != "00001" || ev.To != string(ticket.Done) || ev.Actor != string(ticket.Rotor) ||
		!strings.Contains(ev.Detail, "fast-forwarded main") || ev != res.Event {
		t.Fatalf("event %+v (result %+v)", ev, res.Event)
	}
	if _, err := merge.PrepareLocal(ctx, g, cfg, id1); err == nil || !strings.Contains(err.Error(), "job 00001 is done, not merging") {
		t.Errorf("PrepareLocal on a done feature: %v", err)
	}
}

func TestMergeLocalRefusesDirtyCheckout(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.WriteFile(t, cfg.Root, ".gitignore", "jobs/\n.rotor/\nmore\n")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	_, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, true)
	if _, ok := errors.AsType[*merge.DirtyError](err); !ok {
		t.Fatalf("MergeLocal = %v, want a DirtyError", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "uncommitted changes") || !strings.Contains(msg, ".gitignore") || !strings.Contains(msg, "commit or stash") {
		t.Fatalf("message %q", msg)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("main moved")
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want review", s)
	}
}

func TestMergeLocalIgnoresUntrackedFiles(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.WriteFile(t, cfg.Root, "scratch.txt", "x\n")
	if _, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false); err != nil {
		t.Fatal(err)
	}
}

func TestMergeLocalDiverged(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	ctx := t.Context()
	g := gitx.Git{}
	commitOn(t, cfg.Root, "main", "other.txt")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	m, err := merge.PrepareLocal(ctx, g, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if m.FastForward || m.Merged || !strings.Contains(m.Prompt(), "create a merge commit") {
		t.Fatalf("PrepareLocal = %+v, prompt %q", m, m.Prompt())
	}

	// Unconfirmed: refused, nothing changes.
	_, err = merge.MergeLocal(ctx, g, cfg, id1, false)
	if _, ok := errors.AsType[*merge.DivergedError](err); !ok || !strings.Contains(err.Error(), "diverged from main") {
		t.Fatalf("MergeLocal = %v, want a DivergedError", err)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("main moved without confirmation")
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want review", s)
	}

	// Confirmed: a merge commit with both parents.
	res, err := merge.MergeLocal(ctx, g, cfg, id1, true)
	if err != nil {
		t.Fatal(err)
	}
	parents := strings.Fields(testutil.Git(t, cfg.Root, "rev-list", "--parents", "-n1", "HEAD"))
	if len(parents) != 3 || parents[1] != head || parents[2] != testutil.Git(t, cfg.Root, "rev-parse", branch) {
		t.Fatalf("HEAD parents %v, want main %s and the branch", parents, head)
	}
	if msg := testutil.Git(t, cfg.Root, "log", "-1", "--format=%B"); !strings.HasPrefix(msg, "feat(feat): Do the thing\n\n") ||
		!strings.Contains(msg, "rotor job 00001") {
		t.Fatalf("merge message %q", msg)
	}
	if !strings.Contains(res.String(), "merge commit") || status(t, cfg.Data).Status != ticket.Done {
		t.Fatalf("result %q, status %s", res, status(t, cfg.Data).Status)
	}
}

func TestMergeLocalConflictChangesNothing(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.Git(t, cfg.Root, "checkout", "-q", "main")
	testutil.WriteFile(t, cfg.Root, "work.txt", "conflicting\n")
	testutil.Git(t, cfg.Root, "add", "work.txt")
	testutil.Git(t, cfg.Root, "commit", "-q", "-m", "conflict")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	_, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, true)
	if ce, ok := errors.AsType[*merge.LocalConflictError](err); !ok || !slices.Equal(ce.Files, []string{"work.txt"}) ||
		!strings.Contains(err.Error(), "work.txt") {
		t.Fatalf("MergeLocal = %v, want a conflict on work.txt", err)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("main moved")
	}
	if st := testutil.Git(t, cfg.Root, "status", "--porcelain", "--untracked-files=no"); st != "" {
		t.Fatalf("main checkout left dirty: %q", st)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want review", s)
	}
}

func TestMergeLocalAlreadyMerged(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.Git(t, cfg.Root, "merge", "-q", "--ff-only", branch)
	m, err := merge.PrepareLocal(t.Context(), gitx.Git{}, cfg, id1)
	if err != nil || !m.Merged {
		t.Fatalf("PrepareLocal = %+v, %v; want merged", m, err)
	}
	if _, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
}

func TestPrepareLocalRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) config.Config
		want  string
	}{
		{"not in merging", func(t *testing.T) config.Config {
			return project(t, config.MergeLocal, ticket.Grading)
		}, "is grading, not merging"},
		{"merge policy pr with a remote", func(t *testing.T) config.Config {
			cfg := project(t, config.MergePR, ticket.Merging, `pr: "https://example.invalid/pr/7"`)
			withRemote(t, cfg.Root)
			return cfg
		}, "merges through https://example.invalid/pr/7, not locally"},
		{"another branch checked out", func(t *testing.T) config.Config {
			cfg := project(t, config.MergeLocal, ticket.Merging)
			withRemote(t, cfg.Root)
			testutil.Git(t, cfg.Root, "checkout", "-q", "-b", "side")
			return cfg
		}, "has side checked out, not the default branch main"},
		{"detached HEAD", func(t *testing.T) config.Config {
			cfg := project(t, config.MergeLocal, ticket.Merging)
			withRemote(t, cfg.Root)
			testutil.Git(t, cfg.Root, "checkout", "-q", "--detach")
			return cfg
		}, "detached HEAD"},
		{"a ticket", func(t *testing.T) config.Config {
			return project(t, config.MergeLocal, ticket.Merging)
		}, "is a ticket"},
		{"no branch", func(t *testing.T) config.Config {
			cfg := project(t, config.MergeLocal, ticket.Merging)
			testutil.Git(t, cfg.Root, "branch", "-q", "-D", branch)
			return cfg
		}, "branch " + branch + " doesn't exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.setup(t)
			id := id1
			if tc.name == "a ticket" {
				id = ticket.ID{Job: 1, Number: 1}
			}
			_, err := merge.PrepareLocal(t.Context(), gitx.Git{}, cfg, id)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PrepareLocal = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMergeLocalFallbackWithoutRemote(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging)
	m, err := merge.PrepareLocal(t.Context(), gitx.Git{}, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Warning, "falling back to local") {
		t.Fatalf("Warning = %q", m.Warning)
	}
}

// squashProject is project with local_squash on and the job's branch three commits ahead of main.
func squashProject(t *testing.T, extra ...string) config.Config {
	t.Helper()
	cfg := project(t, config.MergeLocal, ticket.Merging, extra...)
	cfg.LocalSquash = true
	commitOn(t, cfg.Root, branch, "two.txt")
	commitOn(t, cfg.Root, branch, "three.txt")
	return cfg
}

func TestMergeLocalSquash(t *testing.T) {
	cfg := squashProject(t, "closes: [PROJ-12]", "branch: "+branch)
	ctx := t.Context()
	g := gitx.Git{}
	testutil.WriteFile(t, cfg.Data, "state/results/00001.md", "## Summary\nDid the thing.\n")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	m, err := merge.PrepareLocal(ctx, g, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Squash || m.Commits != 3 || m.Prompt() != "squash 00001 (3 commits) onto main as one commit?" {
		t.Fatalf("PrepareLocal = %+v, prompt %q", m, m.Prompt())
	}
	res, err := merge.MergeLocal(ctx, g, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if n := testutil.Git(t, cfg.Root, "rev-list", "--count", head+"..HEAD"); n != "1" {
		t.Fatalf("%s new commits on main, want 1", n)
	}
	if p := testutil.Git(t, cfg.Root, "rev-list", "--parents", "-n1", "HEAD"); p != res.Commit+" "+head {
		t.Fatalf("parents line %q, want one parent %s", p, head)
	}
	if files := testutil.Git(t, cfg.Root, "ls-tree", "--name-only", "HEAD"); files != ".gitignore\nthree.txt\ntwo.txt\nwork.txt" {
		t.Fatalf("main's files %q", files)
	}
	msg := testutil.Git(t, cfg.Root, "log", "-1", "--format=%B")
	for _, want := range []string{"feat(feat): Do the thing\n\n## Summary\nDid the thing.\n", "rotor job 00001: Do the thing",
		"Tickets:\n- 00001/01: T1", "## Tracker\n\nFixes PROJ-12", "\n\nRotor-Job: 00001"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if !strings.HasSuffix(msg, "Rotor-Job: 00001") {
		t.Errorf("message doesn't end with the trailer:\n%s", msg)
	}
	if got, want := res.String(), "00001 → done: squashed "+res.Commit[:7]+" onto main"; got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
	if ev := lastEvent(t, cfg.Data); ev.To != string(ticket.Done) || !strings.Contains(ev.Detail, "squashed "+branch+" onto main") {
		t.Errorf("event %+v", ev)
	}
}

func TestMergeLocalSquashDivergedNeedsNoConfirmation(t *testing.T) {
	cfg := squashProject(t)
	commitOn(t, cfg.Root, "main", "other.txt")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
	m, err := merge.PrepareLocal(t.Context(), gitx.Git{}, cfg, id1)
	if err != nil || m.FastForward || !strings.HasPrefix(m.Prompt(), "squash 00001") {
		t.Fatalf("PrepareLocal = %+v, %v", m, err)
	}
	if _, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false); err != nil {
		t.Fatal(err)
	}
	if p := strings.Fields(testutil.Git(t, cfg.Root, "rev-list", "--parents", "-n1", "HEAD")); len(p) != 2 || p[1] != head {
		t.Fatalf("HEAD parents %v, want main %s alone", p, head)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
}

func TestMergeLocalSquashConflictChangesNothing(t *testing.T) {
	cfg := squashProject(t)
	testutil.WriteFile(t, cfg.Root, "work.txt", "main's own\n")
	testutil.Git(t, cfg.Root, "add", "work.txt")
	testutil.Git(t, cfg.Root, "commit", "-q", "-m", "main's work")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	_, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false)
	if _, ok := errors.AsType[*merge.LocalConflictError](err); !ok {
		t.Fatalf("MergeLocal = %v, want a conflict", err)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("main moved")
	}
	if st := testutil.Git(t, cfg.Root, "status", "--porcelain"); st != "" {
		t.Fatalf("main checkout changed: %q", st)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want merging", s)
	}
}

// A rerun once the squash landed, before the job moved to done, only moves it to done.
func TestMergeLocalSquashRerunOnlyFinishes(t *testing.T) {
	cfg := squashProject(t)
	ctx := t.Context()
	res, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	writeJob(t, cfg.Data, ticket.Merging) // as though the done transition never happened
	m, err := merge.PrepareLocal(ctx, gitx.Git{}, cfg, id1)
	if err != nil || !m.Merged {
		t.Fatalf("PrepareLocal = %+v, %v; want already merged", m, err)
	}
	again, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); head != res.Commit || again.Commit != res.Commit {
		t.Fatalf("main at %s after the rerun, want %s", head, res.Commit)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}

	// The branch moves on after all: a new target.
	writeJob(t, cfg.Data, ticket.Merging)
	commitOn(t, cfg.Root, branch, "four.txt")
	if m, err := merge.PrepareLocal(ctx, gitx.Git{}, cfg, id1); err != nil || m.Merged {
		t.Fatalf("PrepareLocal after the branch moved = %+v, %v; want something to land", m, err)
	}
}

// The landing record is saved before the checkout moves, and not rewritten while nothing changes.
func TestMergeLocalLandingRecord(t *testing.T) {
	cfg := squashProject(t)
	ctx := t.Context()
	// An untracked file the squash would overwrite stops the checkout's fast-forward.
	testutil.WriteFile(t, cfg.Root, "two.txt", "in the way\n")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
	if _, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false); err == nil {
		t.Fatal("MergeLocal over an untracked file: want an error")
	}
	path := merge.MergeRecordPath(cfg.Data, id1)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(before), `"base_before": "`+head+`"`) {
		t.Fatalf("record %s", before)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false); err == nil {
		t.Fatal("MergeLocal over an untracked file again: want an error")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) || string(after) != string(before) {
		t.Fatalf("record rewritten: %v %s", err, after)
	}

	if err := os.Remove(cfg.Root + "/two.txt"); err != nil {
		t.Fatal(err)
	}
	res, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(before), `"target": "`+res.Commit+`"`) {
		t.Fatalf("landed %s, not the recorded target: %s", res.Commit, before)
	}
}

// pushProject is squashProject with local_push and an origin; it returns the bare origin too.
func pushProject(t *testing.T) (config.Config, string) {
	t.Helper()
	cfg := squashProject(t)
	cfg.LocalPush = true
	return cfg, withRemote(t, cfg.Root)
}

// pushFromClone commits file to origin's main from a fresh clone, as someone else would.
func pushFromClone(t *testing.T, bare, file string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	testutil.Git(t, t.TempDir(), "clone", "-q", "-b", "main", bare, other)
	testutil.WriteFile(t, other, file, file+" from elsewhere\n")
	testutil.Git(t, other, "add", file)
	testutil.Git(t, other, "commit", "-q", "-m", "add "+file)
	testutil.Git(t, other, "push", "-q", "origin", "main")
	return testutil.Git(t, other, "rev-parse", "HEAD")
}

func TestMergeLocalSquashPush(t *testing.T) {
	cfg, bare := pushProject(t)
	ctx := t.Context()
	remote := pushFromClone(t, bare, "remote.txt") // local main is behind: fetched and fast-forwarded first

	m, err := merge.PrepareLocal(ctx, gitx.Git{}, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if m.Push != "origin/main" || m.Prompt() != "squash 00001 (3 commits) onto main as one commit and push to origin?" {
		t.Fatalf("PrepareLocal = %+v, prompt %q", m, m.Prompt())
	}
	res, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, bare, "rev-parse", "main"); got != res.Commit {
		t.Fatalf("origin's main at %s, want the squash %s", got, res.Commit)
	}
	if head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); head != res.Commit {
		t.Fatalf("local main at %s, want %s", head, res.Commit)
	}
	if p := testutil.Git(t, cfg.Root, "rev-list", "--parents", "-n1", "HEAD"); p != res.Commit+" "+remote {
		t.Fatalf("parents line %q, want the remote's tip %s", p, remote)
	}
	if got, want := res.String(), "00001 → done: squashed "+res.Commit[:7]+" onto main, pushed to origin"; got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
	if ev := lastEvent(t, cfg.Data); !strings.Contains(ev.Detail, "pushed to origin/main") {
		t.Errorf("event %+v", ev)
	}
}

func TestMergeLocalPushFastForward(t *testing.T) {
	cfg, bare := pushProject(t)
	cfg.LocalSquash = false
	res, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	tip := testutil.Git(t, cfg.Root, "rev-parse", branch)
	if got := testutil.Git(t, bare, "rev-parse", "main"); got != tip || res.Commit != tip {
		t.Fatalf("origin's main at %s, want the branch tip %s", got, tip)
	}
	if !strings.HasSuffix(res.String(), ", pushed to origin") {
		t.Errorf("String = %q", res)
	}
}

func TestMergeLocalPushRefusals(t *testing.T) {
	t.Run("local main ahead", func(t *testing.T) {
		cfg, bare := pushProject(t)
		before := testutil.Git(t, bare, "rev-parse", "main")
		commitOn(t, cfg.Root, "main", "local.txt")
		head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
		_, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false)
		if e, ok := errors.AsType[*merge.BaseAheadError](err); !ok || e.Ahead != 1 || !strings.Contains(err.Error(), "push or drop them first") {
			t.Fatalf("MergeLocal = %v, want a BaseAheadError", err)
		}
		if got := testutil.Git(t, bare, "rev-parse", "main"); got != before {
			t.Fatal("pushed anyway")
		}
		if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
			t.Fatal("local main moved")
		}
	})
	t.Run("diverged", func(t *testing.T) {
		cfg, bare := pushProject(t)
		commitOn(t, cfg.Root, "main", "local.txt")
		pushFromClone(t, bare, "remote.txt")
		_, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false)
		if e, ok := errors.AsType[*merge.BaseAheadError](err); !ok || e.Behind != 1 || !strings.Contains(err.Error(), "diverged") {
			t.Fatalf("MergeLocal = %v, want a diverged BaseAheadError", err)
		}
	})
	t.Run("no remote", func(t *testing.T) {
		cfg := squashProject(t)
		cfg.LocalPush = true
		if _, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false); err == nil || !strings.Contains(err.Error(), "turn off local_push") {
			t.Fatalf("MergeLocal = %v", err)
		}
	})
	t.Run("hook refuses", func(t *testing.T) {
		cfg, bare := pushProject(t)
		hook := filepath.Join(bare, "hooks", "pre-receive")
		testutil.WriteFile(t, bare, filepath.Join("hooks", "pre-receive"), "#!/bin/sh\necho 'main is frozen' >&2\nexit 1\n")
		if err := os.Chmod(hook, 0o755); err != nil {
			t.Fatal(err)
		}
		head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
		_, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false)
		if err == nil || !strings.Contains(err.Error(), "main is frozen") {
			t.Fatalf("MergeLocal = %v, want the hook's refusal", err)
		}
		if _, ok := errors.AsType[*merge.RemoteMovedError](err); ok {
			t.Fatal("a hook's refusal is not a moved remote")
		}
		if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
			t.Fatal("local main moved")
		}
		if s := status(t, cfg.Data).Status; s != ticket.Merging {
			t.Fatalf("status %s, want merging", s)
		}
	})
}

// movingGit is a git that, after every fetch, has someone else push file to origin's main: the
// remote moves between rotor's fetch and its push.
func movingGit(t *testing.T, bare string) gitx.Git {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	testutil.Git(t, t.TempDir(), "clone", "-q", "-b", "main", bare, other)
	testutil.WriteFile(t, other, "moved.txt", "moved\n")
	testutil.Git(t, other, "add", "moved.txt")
	testutil.Git(t, other, "commit", "-q", "-m", "moved")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" + real + " \"$@\"\nrc=$?\n" +
		"case \" $* \" in *\" fetch \"*) " + real + " -C '" + other + "' push -q origin main ;; esac\nexit $rc\n"
	path := filepath.Join(t.TempDir(), "git")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return gitx.Git{Bin: path}
}

func TestMergeLocalPushRemoteMoved(t *testing.T) {
	cfg, bare := pushProject(t)
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
	_, err := merge.MergeLocal(t.Context(), movingGit(t, bare), cfg, id1, false)
	if _, ok := errors.AsType[*merge.RemoteMovedError](err); !ok || err.Error() != "origin/main moved: run it again" {
		t.Fatalf("MergeLocal = %v, want a RemoteMovedError", err)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("local main moved")
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want merging", s)
	}
	// Run again: it builds on the moved remote and lands.
	res, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, bare, "rev-parse", "main"); got != res.Commit {
		t.Fatalf("origin's main at %s, want %s", got, res.Commit)
	}
	if files := testutil.Git(t, cfg.Root, "ls-tree", "--name-only", "HEAD"); !strings.Contains(files, "moved.txt") {
		t.Fatalf("main lacks the remote's commit: %q", files)
	}
}

// A rerun after the push landed but before the checkout moved fast-forwards and finishes, pushing
// nothing new.
func TestMergeLocalPushRerunAfterPush(t *testing.T) {
	cfg, bare := pushProject(t)
	ctx := t.Context()
	testutil.WriteFile(t, cfg.Root, "two.txt", "in the way\n") // stops the checkout's fast-forward
	if _, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false); err == nil {
		t.Fatal("MergeLocal over an untracked file: want an error")
	}
	pushed := testutil.Git(t, bare, "rev-parse", "main")
	rec, err := os.ReadFile(merge.MergeRecordPath(cfg.Data, id1))
	if err != nil || !strings.Contains(string(rec), `"target": "`+pushed+`"`) {
		t.Fatalf("origin's main %s, record %s (%v)", pushed, rec, err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want merging", s)
	}

	if err := os.Remove(filepath.Join(cfg.Root, "two.txt")); err != nil {
		t.Fatal(err)
	}
	res, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit != pushed || !res.Merged || testutil.Git(t, bare, "rev-parse", "main") != pushed {
		t.Fatalf("rerun landed %s (merged %v), want only the pushed %s", res.Commit, res.Merged, pushed)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
}
