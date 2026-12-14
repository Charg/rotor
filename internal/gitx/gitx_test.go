package gitx_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/testutil"
)

func TestMainRoot(t *testing.T) {
	repo := testutil.GitRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feature", wt)

	g := gitx.Git{}
	for name, dir := range map[string]string{
		"main checkout":   repo,
		"subdirectory":    testutil.Mkdir(t, repo, "a", "b"),
		"linked worktree": wt,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := g.MainRoot(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if got != repo {
				t.Fatalf("MainRoot(%s) = %s, want %s", dir, got, repo)
			}
		})
	}
}

func TestMainRootOutsideRepo(t *testing.T) {
	if _, err := (gitx.Git{}).MainRoot(t.Context(), t.TempDir()); err == nil {
		t.Fatal("want error outside a repository")
	}
}

func TestWorktreeLifecycle(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	wt := filepath.Join(repo+"-wt", "00001-04")

	created, err := g.AddWorktree(ctx, repo, wt, "rotor/00001-04-x", "HEAD")
	if err != nil || !created {
		t.Fatalf("AddWorktree = %v, %v; want created", created, err)
	}
	if ok, _ := g.BranchExists(ctx, repo, "rotor/00001-04-x"); !ok {
		t.Fatal("branch not created")
	}
	paths, err := g.Worktrees(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != repo || paths[1] != wt {
		t.Fatalf("Worktrees = %v", paths)
	}
	testutil.WriteFile(t, wt, "dirty.txt", "uncommitted")

	if err := g.RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree dir still there: %v", err)
	}
	// The branch survives its worktree, and a second AddWorktree reuses it.
	created, err = g.AddWorktree(ctx, repo, wt, "rotor/00001-04-x", "HEAD")
	if err != nil || created {
		t.Fatalf("AddWorktree on existing branch = %v, %v; want reused", created, err)
	}
	if err := g.RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatal(err)
	}
	if err := g.DeleteBranch(ctx, repo, "rotor/00001-04-x"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := g.BranchExists(ctx, repo, "rotor/00001-04-x"); ok {
		t.Fatal("branch not deleted")
	}
	// Both are idempotent.
	if err := g.RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatalf("RemoveWorktree again: %v", err)
	}
	if err := g.DeleteBranch(ctx, repo, "rotor/00001-04-x"); err != nil {
		t.Fatalf("DeleteBranch again: %v", err)
	}
}

func TestRemote(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	if r, err := g.Remote(ctx, repo); err != nil || r != "" {
		t.Fatalf("Remote with none = %q, %v", r, err)
	}
	testutil.Git(t, repo, "remote", "add", "upstream", "https://example.invalid/u.git")
	if r, _ := g.Remote(ctx, repo); r != "upstream" {
		t.Fatalf("Remote = %q, want upstream", r)
	}
	testutil.Git(t, repo, "remote", "add", "origin", "https://example.invalid/o.git")
	if r, _ := g.Remote(ctx, repo); r != "origin" {
		t.Fatalf("Remote = %q, want origin", r)
	}
}

func TestDefaultBranch(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	testutil.Git(t, repo, "checkout", "-q", "-b", "side")
	if b, err := g.DefaultBranch(ctx, repo, ""); err != nil || b != "side" {
		t.Fatalf("DefaultBranch without remote = %q, %v; want the checked-out branch", b, err)
	}
	testutil.Git(t, repo, "remote", "add", "origin", "https://example.invalid/o.git")
	if b, _ := g.DefaultBranch(ctx, repo, "origin"); b != "side" {
		t.Fatalf("DefaultBranch without origin/HEAD = %q, want side", b)
	}
	testutil.Git(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	testutil.Git(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if b, _ := g.DefaultBranch(ctx, repo, "origin"); b != "main" {
		t.Fatalf("DefaultBranch = %q, want main", b)
	}
	testutil.Git(t, repo, "checkout", "-q", "--detach")
	if _, err := g.CurrentBranch(ctx, repo); err != gitx.ErrDetached {
		t.Fatalf("CurrentBranch detached = %v, want ErrDetached", err)
	}
}

func TestChangesAndIsAncestor(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	testutil.WriteFile(t, repo, "a.txt", "a\n")
	if c, err := g.Changes(ctx, repo); err != nil || len(c) != 0 {
		t.Fatalf("Changes with only an untracked file = %v, %v; want none", c, err)
	}
	testutil.Git(t, repo, "add", "a.txt")
	if c, _ := g.Changes(ctx, repo); len(c) != 1 {
		t.Fatalf("Changes with a staged file = %v", c)
	}
	testutil.Git(t, repo, "commit", "-q", "-m", "a")
	if ok, err := g.IsAncestor(ctx, repo, "HEAD~1", "HEAD"); err != nil || !ok {
		t.Fatalf("IsAncestor(HEAD~1, HEAD) = %v, %v", ok, err)
	}
	if ok, err := g.IsAncestor(ctx, repo, "HEAD", "HEAD~1"); err != nil || ok {
		t.Fatalf("IsAncestor(HEAD, HEAD~1) = %v, %v", ok, err)
	}
	if _, err := g.IsAncestor(ctx, repo, "nope", "HEAD"); err == nil {
		t.Fatal("IsAncestor of an unknown ref: want error")
	}
}

func TestDirtyAndUnmerged(t *testing.T) {
	ctx, g := t.Context(), gitx.Git{}
	repo := testutil.GitRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feature", wt)

	if dirty, err := g.Dirty(ctx, wt); err != nil || dirty {
		t.Errorf("fresh worktree: dirty %v, %v", dirty, err)
	}
	if n, err := g.Unmerged(ctx, repo, "feature"); err != nil || n != 0 {
		t.Errorf("fresh branch: %d commits, %v", n, err)
	}
	// An untracked file is uncommitted work too; an ignored one is not.
	testutil.WriteFile(t, wt, ".gitignore", "ignored\n")
	if dirty, _ := g.Dirty(ctx, wt); !dirty {
		t.Error("untracked file: not dirty")
	}
	testutil.Git(t, wt, "add", ".gitignore")
	testutil.Git(t, wt, "commit", "-q", "-m", "ignore")
	testutil.WriteFile(t, wt, "ignored", "x\n")
	if dirty, _ := g.Dirty(ctx, wt); dirty {
		t.Error("ignored file: dirty")
	}
	testutil.Git(t, wt, "commit", "-q", "--allow-empty", "-m", "two")
	if n, err := g.Unmerged(ctx, repo, "feature"); err != nil || n != 2 {
		t.Errorf("two commits: %d, %v", n, err)
	}

	// Commits the remote's default branch already has are its base, not the branch's own work.
	origin := testutil.GitRepo(t)
	testutil.Git(t, repo, "remote", "add", "origin", origin)
	testutil.Git(t, repo, "fetch", "-q", "origin", "main")
	testutil.Git(t, wt, "reset", "-q", "--hard", "origin/main")
	if n, err := g.Unmerged(ctx, repo, "feature"); err != nil || n != 0 {
		t.Errorf("branch at origin/main: %d commits, %v", n, err)
	}
}

func TestConflicts(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	commit := func(file, body string) {
		testutil.WriteFile(t, repo, file, body)
		testutil.Git(t, repo, "add", file)
		testutil.Git(t, repo, "commit", "-q", "-m", file)
	}
	commit("a.txt", "a\n")
	testutil.Git(t, repo, "branch", "side")
	commit("a.txt", "main\n")
	commit("b.txt", "main\n")
	testutil.Git(t, repo, "checkout", "-q", "side")
	commit("c.txt", "side\n")
	if c, err := g.Conflicts(ctx, repo, "side", "main"); err != nil || len(c) != 0 {
		t.Fatalf("Conflicts of a clean merge = %v, %v", c, err)
	}
	commit("a.txt", "side\n")
	commit("b.txt", "side\n")
	if c, err := g.Conflicts(ctx, repo, "side", "main"); err != nil || !slices.Equal(c, []string{"a.txt", "b.txt"}) {
		t.Fatalf("Conflicts = %v, %v; want a.txt b.txt", c, err)
	}
	if _, err := g.Conflicts(ctx, repo, "side", "nope"); err == nil {
		t.Fatal("Conflicts with an unknown ref: want error")
	}
}

func TestChangedFilesAndReadFile(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	commit := func(msg string) {
		testutil.Git(t, repo, "add", "-A")
		testutil.Git(t, repo, "commit", "-q", "-m", msg)
	}
	testutil.WriteFile(t, repo, "README.md", "readme\n")
	testutil.WriteFile(t, repo, "gone.txt", "gone\n")
	testutil.WriteFile(t, repo, "old name.txt", "renamed\n")
	commit("base")
	testutil.Git(t, repo, "checkout", "-q", "-b", "spike")
	testutil.WriteFile(t, repo, "README.md", "changed\n")
	testutil.WriteFile(t, repo, "proto/x/a b.py", "print(1)\n")
	testutil.Git(t, repo, "rm", "-q", "gone.txt")
	testutil.Git(t, repo, "mv", "old name.txt", "new name.txt")
	commit("spike")
	testutil.Git(t, repo, "checkout", "-q", "main")
	testutil.WriteFile(t, repo, "main-only.txt", "main\n")
	commit("main moves on")

	got, err := g.ChangedFiles(ctx, repo, "main", "spike")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"README.md", "new name.txt", "proto/x/a b.py"}; !slices.Equal(got, want) {
		t.Fatalf("ChangedFiles = %q, want %q", got, want)
	}
	if got, err := g.ChangedFiles(ctx, repo, "main", "main"); err != nil || len(got) != 0 {
		t.Fatalf("ChangedFiles of an unchanged branch = %q, %v", got, err)
	}
	got, err = g.DiffFiles(ctx, repo, "main", "spike")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"README.md", "gone.txt", "new name.txt", "old name.txt", "proto/x/a b.py"}; !slices.Equal(got, want) {
		t.Fatalf("DiffFiles = %q, want %q", got, want)
	}
	spike, err := g.Rev(ctx, repo, "spike")
	if err != nil || spike != testutil.Git(t, repo, "rev-parse", "spike") {
		t.Fatalf("Rev = %q, %v", spike, err)
	}
	if _, err := g.Rev(ctx, repo, "refs/heads/nope"); err == nil {
		t.Fatal("Rev of a missing branch: want error")
	}
	data, err := g.ReadFile(ctx, repo, "spike", "proto/x/a b.py")
	if err != nil || string(data) != "print(1)\n" {
		t.Fatalf("ReadFile = %q, %v", data, err)
	}
	if _, err := g.ReadFile(ctx, repo, "spike", "gone.txt"); err == nil {
		t.Fatal("ReadFile of a deleted file: want error")
	}
}
