package gitx_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/testutil"
)

func TestDetachedWorktree(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	first := testutil.Git(t, repo, "rev-parse", "HEAD")
	testutil.WriteFile(t, repo, "app/main.go", "package main\n")
	testutil.Git(t, repo, "add", ".")
	testutil.Git(t, repo, "commit", "-q", "-m", "app")
	second := testutil.Git(t, repo, "rev-parse", "HEAD")

	wt := filepath.Join(t.TempDir(), "ship")
	if err := g.AddDetached(ctx, repo, wt, first); err != nil {
		t.Fatal(err)
	}
	if head, _ := g.Rev(ctx, wt, "HEAD"); head != first {
		t.Fatalf("head = %s, want %s", head, first)
	}
	if b, _ := g.CurrentBranch(ctx, wt); b != "" {
		t.Fatalf("branch = %q, want detached", b)
	}
	// A cache the build left, and a tracked file it changed.
	testutil.WriteFile(t, wt, "cache/x", "warm")
	testutil.WriteFile(t, wt, "README.md", "changed")
	if err := g.CheckoutDetached(ctx, wt, second); err != nil {
		t.Fatal(err)
	}
	if head, _ := g.Rev(ctx, wt, "HEAD"); head != second {
		t.Fatalf("head = %s, want %s", head, second)
	}
	if _, err := os.Stat(filepath.Join(wt, "cache", "x")); err != nil {
		t.Errorf("the untracked cache went: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, "app", "main.go")); err != nil {
		t.Errorf("not checked out: %v", err)
	}
	if b, _ := g.CurrentBranch(ctx, wt); b != "" {
		t.Fatalf("branch = %q, want detached", b)
	}
}

func TestChangedBetween(t *testing.T) {
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	testutil.WriteFile(t, repo, "docs/a.md", "a")
	testutil.WriteFile(t, repo, "gone.txt", "x")
	testutil.Git(t, repo, "add", ".")
	testutil.Git(t, repo, "commit", "-q", "-m", "one")
	a := testutil.Git(t, repo, "rev-parse", "HEAD")
	testutil.WriteFile(t, repo, "app/main.go", "package main\n")
	testutil.Git(t, repo, "rm", "-q", "gone.txt")
	testutil.Git(t, repo, "add", ".")
	testutil.Git(t, repo, "commit", "-q", "-m", "two")
	b := testutil.Git(t, repo, "rev-parse", "HEAD")

	got, err := g.ChangedBetween(ctx, repo, a, b)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"app/main.go", "gone.txt"}; !slices.Equal(got, want) {
		t.Fatalf("ChangedBetween = %q, want %q", got, want)
	}
	if got, err := g.ChangedBetween(ctx, repo, b, b); err != nil || len(got) != 0 {
		t.Fatalf("ChangedBetween(b, b) = %q, %v", got, err)
	}
}
