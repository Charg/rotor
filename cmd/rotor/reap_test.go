package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// staleRepo is a project with a failed job's clean worktree, a dirty orphan worktree and a
// worktree whose directory was deleted, all under its worktree_root. It returns the repo and the
// three paths. worktree_root goes through a symlink, as macOS's /tmp does: git lists resolved
// paths, and the listing must still name them as configured.
func staleRepo(t *testing.T) (repo, failed, orphan, missing string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := os.Symlink(t.TempDir(), wt); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, repo, config.FileName, "worktree_root = \""+wt+"\"\n")
	data := dataDir(t, repo)
	testutil.WriteFile(t, data, "jobs/gone-00001/spec.md", "---\nstatus: failed\n---\n# Gone\n")
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	f, err := job.Find(data, 1)
	if err != nil {
		t.Fatal(err)
	}
	plan := dispatch.JobPlanFor(cfg, f)
	failed, orphan, missing = plan.Worktree, filepath.Join(wt, "00009"), filepath.Join(wt, "00012")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", plan.Branch, failed)
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "rotor/00009-x", orphan)
	testutil.WriteFile(t, orphan, "wip.txt", "wip\n")
	testutil.Git(t, repo, "worktree", "add", "-q", "--detach", missing, "HEAD")
	if err := os.RemoveAll(missing); err != nil {
		t.Fatal(err)
	}
	return repo, failed, orphan, missing
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func TestReapStaleCmd(t *testing.T) {
	repo, failed, orphan, missing := staleRepo(t)
	fakeCore(t)

	for _, args := range [][]string{{"reap", "--stale", "00001"}, {"reap", "--yes", "00001"}, {"reap"}} {
		if _, _, err := run(t, append([]string{"-C", repo}, args...)...); err == nil {
			t.Errorf("%q: no error", args)
		}
	}

	// The dry run lists everything, changes nothing and works while a board holds the lock.
	release, err := lock.Acquire(dataDir(t, repo))
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "reap", "--stale")
	release()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"job leftovers (1):\n  00001 (failed): worktree " + failed + ", branch rotor/00001-gone - safe\n",
		"orphan worktree (1):\n  " + orphan + " (branch rotor/00009-x) - unsafe: worktree has uncommitted changes\n",
		"missing worktree directory (1):\n  " + missing + " - safe\n",
		"Remove the safe ones with `rotor reap --stale --yes` (add --force for the 1 unsafe).",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if !exists(t, failed) || !exists(t, orphan) || !gitLists(t, repo, missing) {
		t.Fatal("the dry run removed something")
	}

	// --yes removes the safe items and skips the unsafe orphan.
	out, _, err = run(t, "-C", repo, "reap", "--stale", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		missing + ": pruned",
		"00001: removed worktree " + failed + "; branch rotor/00001-gone",
		orphan + " (branch rotor/00009-x): skipped: worktree has uncommitted changes",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("--yes output lacks %q:\n%s", want, out)
		}
	}
	if exists(t, failed) || !exists(t, orphan) || gitLists(t, repo, missing) {
		t.Fatalf("after --yes: failed %v, orphan %v\n%s", exists(t, failed), exists(t, orphan), out)
	}

	// --force adds the unsafe orphan; its branch is kept.
	out, _, err = run(t, "-C", repo, "reap", "--stale", "--yes", "--force")
	if err != nil {
		t.Fatal(err)
	}
	if want := orphan + " (branch rotor/00009-x): removed; branch rotor/00009-x kept"; !strings.Contains(out, want) {
		t.Errorf("--force output lacks %q:\n%s", want, out)
	}
	if exists(t, orphan) {
		t.Error("orphan kept with --force")
	}
	testutil.Git(t, repo, "rev-parse", "--verify", "--quiet", "refs/heads/rotor/00009-x")

	out, _, err = run(t, "-C", repo, "reap", "--stale")
	if err != nil || strings.TrimSpace(out) != "nothing stale" {
		t.Errorf("after: %q, %v", out, err)
	}
}

// An orphaned slot record (its worktree gone) is listed, always safe, and freed with --yes.
func TestReapStaleSlot(t *testing.T) {
	repo, _, _, _ := staleRepo(t)
	fakeCore(t)
	data := dataDir(t, repo)
	gone := filepath.Join(t.TempDir(), "00007")
	if err := slot.Claim(data, slot.Record{Slot: 2, Worktree: gone, Job: "00007"}); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "reap", "--stale")
	if err != nil {
		t.Fatal(err)
	}
	if want := "orphaned slot (1):\n  slot 2: " + gone + " (gone) - safe\n"; !strings.Contains(out, want) {
		t.Errorf("dry run lacks %q:\n%s", want, out)
	}
	if !exists(t, slot.Path(data, 2)) {
		t.Fatal("the dry run freed the slot")
	}
	out, _, err = run(t, "-C", repo, "reap", "--stale", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if want := "slot 2: " + gone + " (gone): freed"; !strings.Contains(out, want) {
		t.Errorf("--yes output lacks %q:\n%s", want, out)
	}
	if exists(t, slot.Path(data, 2)) {
		t.Error("slot record kept")
	}
}

// reap --stale --yes removes a goal's measure worktree no measurer runs in: teardown first, then
// the worktree, and the goal's slot is freed.
func TestReapStaleMeasure(t *testing.T) {
	repo, _, _, _ := staleRepo(t)
	fakeCore(t)
	torn := filepath.Join(t.TempDir(), "torn")
	toml, err := os.ReadFile(filepath.Join(repo, config.FileName))
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, repo, config.FileName, string(toml)+"teardown = [\"touch "+torn+"\"]\n[slots]\nmin = 1\nmax = 3\n")
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	d := &dispatch.Dispatcher{Config: cfg, Git: gitx.Git{}}
	path := dispatch.MeasureWorktree(cfg, "port")
	head := testutil.Git(t, repo, "rev-parse", "HEAD")
	if err := d.AddDetached(t.Context(), cfg, path, head, dispatch.GoalOwner("port")); err != nil {
		t.Fatal(err)
	}
	recs, err := slot.List(cfg.Data)
	if err != nil || len(recs) != 1 || recs[0].Goal != "port" {
		t.Fatalf("slots = %+v, %v; want the goal's", recs, err)
	}
	out, _, err := run(t, "-C", repo, "reap", "--stale", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if want := "goal port: " + path + ": removed"; !strings.Contains(out, want) {
		t.Errorf("--yes output lacks %q:\n%s", want, out)
	}
	if exists(t, path) || gitLists(t, repo, path) {
		t.Error("measure worktree kept")
	}
	if !exists(t, torn) {
		t.Error("teardown didn't run")
	}
	if recs, err := slot.List(cfg.Data); err != nil || len(recs) != 0 {
		t.Errorf("slots = %+v, %v; want none", recs, err)
	}
}

// Without a core the dry run lists what it can and says terminals weren't checked; --yes needs
// the core.
func TestReapStaleNoCore(t *testing.T) {
	repo, _, _, _ := staleRepo(t)
	old := newCore
	newCore = func(context.Context) (hc.API, error) { return nil, hc.ErrNoCore }
	t.Cleanup(func() { newCore = old })
	out, _, err := run(t, "-C", repo, "reap", "--stale")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "note: no herdr core") || !strings.Contains(out, "00001 (failed)") {
		t.Errorf("output:\n%s", out)
	}
	if _, _, err := run(t, "-C", repo, "reap", "--stale", "--yes"); err == nil {
		t.Error("--yes without a core")
	}
}

// gitLists reports whether git still lists a worktree named as path is (git lists resolved paths,
// and path may be gone, so only its name is compared).
func gitLists(t *testing.T, repo, path string) bool {
	t.Helper()
	for p := range strings.Lines(testutil.Git(t, repo, "worktree", "list", "--porcelain")) {
		if w, ok := strings.CutPrefix(strings.TrimSpace(p), "worktree "); ok && filepath.Base(w) == filepath.Base(path) {
			return true
		}
	}
	return false
}

// A job whose spec doesn't parse is not gone: reap --stale --yes leaves its worktree alone.
func TestReapStaleKeepsUnreadJob(t *testing.T) {
	repo, _, _, _ := staleRepo(t)
	fakeCore(t)
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dataDir(t, repo), "jobs/live-00002/spec.md", "---\nstatus: in-progress\nblocked_by: [\n---\n# Live\n")
	live := filepath.Join(cfg.WorktreeDir(), "00002")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "rotor/00002-live", live)

	out, _, err := run(t, "-C", repo, "reap", "--stale")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, live) {
		t.Errorf("the unread job's worktree is listed:\n%s", out)
	}
	if out, _, err = run(t, "-C", repo, "reap", "--stale", "--yes"); err != nil {
		t.Fatal(err)
	}
	if !exists(t, live) {
		t.Errorf("--yes removed the unread job's worktree:\n%s", out)
	}
}

// branches is the repo's local rotor/* branches, one per line.
func branches(t *testing.T, repo string) string {
	t.Helper()
	return strings.TrimSpace(testutil.Git(t, repo, "branch", "--list", "--format=%(refname:short)", "rotor/*"))
}

// --force reaps an active job and backs its branch up; --delete-branch deletes a branch with
// commits instead; the two combine; --delete-branch alone never reaps an active job.
func TestReapDeleteBranchCmd(t *testing.T) {
	// dispatched is a project whose job 00001 is dispatched (in progress) with a commit on its branch.
	dispatched := func(t *testing.T) (repo, wt string, f *job.Job) {
		t.Helper()
		repo, wt = readyProject(t)
		fakeCore(t)
		if _, _, err := run(t, "-C", wt, "dispatch", "00001"); err != nil {
			t.Fatal(err)
		}
		f, err := job.Find(dataDir(t, repo), 1)
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, f.Worktree, "a.txt", "a\n")
		testutil.Git(t, f.Worktree, "add", "a.txt")
		testutil.Git(t, f.Worktree, "commit", "-q", "-m", "a")
		return repo, wt, f
	}

	t.Run("force backs the branch up", func(t *testing.T) {
		repo, wt, f := dispatched(t)
		out, _, err := run(t, "-C", wt, "reap", "--force", "00001")
		if err != nil {
			t.Fatal(err)
		}
		if got := branches(t, repo); got != "rotor/backup/00001" {
			t.Errorf("branches = %q, want the backup only\n%s", got, out)
		}
		if exists(t, f.Worktree) {
			t.Error("worktree kept")
		}
	})

	t.Run("delete-branch alone refuses an active job", func(t *testing.T) {
		repo, wt, f := dispatched(t)
		if _, _, err := run(t, "-C", wt, "reap", "--delete-branch", "00001"); err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("err = %v", err)
		}
		if !exists(t, f.Worktree) || branches(t, repo) != f.Branch {
			t.Errorf("refused reap touched the job: branches %q", branches(t, repo))
		}
	})

	t.Run("force and delete-branch do both", func(t *testing.T) {
		repo, wt, f := dispatched(t)
		out, _, err := run(t, "-C", wt, "reap", "--force", "--delete-branch", "00001")
		if err != nil {
			t.Fatal(err)
		}
		if got := branches(t, repo); got != "" {
			t.Errorf("branches = %q, want none\n%s", got, out)
		}
		if exists(t, f.Worktree) {
			t.Error("worktree kept")
		}
	})

	t.Run("delete-branch deletes a failed job's branch", func(t *testing.T) {
		repo, wt, f := dispatched(t)
		if _, _, err := job.Transition(dataDir(t, repo), job.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
			t.Fatal(err)
		}
		out, _, err := run(t, "-C", wt, "reap", "--delete-branch", "00001")
		if err != nil {
			t.Fatal(err)
		}
		if got := branches(t, repo); got != "" {
			t.Errorf("branches = %q, want none\n%s", got, out)
		}
		if exists(t, f.Worktree) {
			t.Error("worktree kept")
		}
	})

	t.Run("stale takes no delete-branch", func(t *testing.T) {
		repo, _ := readyProject(t)
		fakeCore(t)
		if _, _, err := run(t, "-C", repo, "reap", "--stale", "--delete-branch"); err == nil {
			t.Error("--stale --delete-branch: no error")
		}
	})
}
