package gitx_test

import (
	"os"
	"path/filepath"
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
