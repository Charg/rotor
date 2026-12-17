package gitx_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/testutil"
)

// identity gives git commands the tests run through gitx an author and committer.
func identity(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "rotor-test")
	t.Setenv("GIT_AUTHOR_EMAIL", "rotor@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "rotor-test")
	t.Setenv("GIT_COMMITTER_EMAIL", "rotor@example.invalid")
}

// commitFile commits body to file in dir with message file.
func commitFile(t *testing.T, dir, file, body string) {
	t.Helper()
	testutil.WriteFile(t, dir, file, body)
	testutil.Git(t, dir, "add", file)
	testutil.Git(t, dir, "commit", "-q", "-m", file)
}

// state is what a landing helper must leave alone: HEAD, the index and the work tree.
func state(t *testing.T, dir string) string {
	t.Helper()
	return testutil.Git(t, dir, "rev-parse", "HEAD") + "\n" + testutil.Git(t, dir, "write-tree") + "\n" +
		testutil.Git(t, dir, "status", "--porcelain", "--untracked-files=all")
}

func TestMergeTreeCommitTreeSquash(t *testing.T) {
	identity(t)
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	commitFile(t, repo, "a.txt", "a\n")
	testutil.Git(t, repo, "branch", "side")
	commitFile(t, repo, "m.txt", "main\n")
	testutil.Git(t, repo, "checkout", "-q", "side")
	commitFile(t, repo, "s1.txt", "1\n")
	commitFile(t, repo, "s2.txt", "2\n")
	commitFile(t, repo, "s3.txt", "3\n")
	testutil.Git(t, repo, "checkout", "-q", "main")
	before := state(t, repo)
	onto := testutil.Git(t, repo, "rev-parse", "main")

	tree, err := g.MergeTree(ctx, repo, "main", "side")
	if err != nil {
		t.Fatal(err)
	}
	sha, err := g.CommitTree(ctx, repo, tree, []string{"main"}, "squash\n\nbody\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := state(t, repo); got != before {
		t.Fatalf("checkout changed:\n%s\nwant\n%s", got, before)
	}
	if p := testutil.Git(t, repo, "rev-list", "--parents", "-n", "1", sha); p != sha+" "+onto {
		t.Fatalf("parents line %q, want one parent %s", p, onto)
	}
	if msg := testutil.Git(t, repo, "log", "-1", "--format=%B", sha); msg != "squash\n\nbody" {
		t.Fatalf("message %q", msg)
	}
	// The tree is what merging the branch gives.
	testutil.Git(t, repo, "merge", "-q", "--no-edit", "side")
	if want := testutil.Git(t, repo, "rev-parse", "HEAD^{tree}"); tree != want {
		t.Fatalf("tree %s, want the merge's %s", tree, want)
	}
	if files := testutil.Git(t, repo, "ls-tree", "--name-only", sha); files != "a.txt\nm.txt\ns1.txt\ns2.txt\ns3.txt" {
		t.Fatalf("files %q", files)
	}
}

func TestCommitTreeTwoParents(t *testing.T) {
	identity(t)
	repo := testutil.GitRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	testutil.Git(t, repo, "branch", "side")
	commitFile(t, repo, "m.txt", "main\n")
	testutil.Git(t, repo, "checkout", "-q", "side")
	commitFile(t, repo, "s.txt", "side\n")
	testutil.Git(t, repo, "checkout", "-q", "main")
	tree, err := g.MergeTree(ctx, repo, "main", "side")
	if err != nil {
		t.Fatal(err)
	}
	sha, err := g.CommitTree(ctx, repo, tree, []string{"main", "side"}, "merge")
	if err != nil {
		t.Fatal(err)
	}
	want := sha + " " + testutil.Git(t, repo, "rev-parse", "main") + " " + testutil.Git(t, repo, "rev-parse", "side")
	if p := testutil.Git(t, repo, "rev-list", "--parents", "-n", "1", sha); p != want {
		t.Fatalf("parents line %q, want %q", p, want)
	}
}

func TestMergeTreeConflict(t *testing.T) {
	repo := testutil.GitRepo(t)
	ctx := t.Context()
	commitFile(t, repo, "a.txt", "a\n")
	testutil.Git(t, repo, "branch", "side")
	commitFile(t, repo, "a.txt", "main\n")
	testutil.Git(t, repo, "checkout", "-q", "side")
	commitFile(t, repo, "a.txt", "side\n")
	commitFile(t, repo, "b.txt", "side\n")
	testutil.Git(t, repo, "checkout", "-q", "main")
	testutil.WriteFile(t, repo, "untracked.txt", "x\n")
	before := state(t, repo)

	tree, err := gitx.Git{}.MergeTree(ctx, repo, "main", "side")
	ce, ok := errors.AsType[*gitx.ConflictError](err)
	if !ok || tree != "" || !slices.Equal(ce.Files, []string{"a.txt"}) {
		t.Fatalf("MergeTree = %q, %v; want a *ConflictError on a.txt", tree, err)
	}
	if !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("error %q names no file", err)
	}
	if got := state(t, repo); got != before {
		t.Fatalf("checkout changed:\n%s\nwant\n%s", got, before)
	}
	if _, err := (gitx.Git{}).MergeTree(ctx, repo, "main", "nope"); err == nil {
		t.Fatal("MergeTree with an unknown ref: want an error")
	}
}

func TestPushCommit(t *testing.T) {
	r := newFFRepo(t)
	g := gitx.Git{}
	ctx := t.Context()
	commitFile(t, r.repo, "a.txt", "a\n")
	sha := r.rev(t, "HEAD")
	if err := g.PushCommit(ctx, r.repo, "origin", sha, "main"); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, r.origin, "rev-parse", "main"); got != sha {
		t.Fatalf("origin main = %s, want %s", got, sha)
	}

	// The remote moves on: our next commit is not a fast-forward of it.
	testutil.Git(t, r.other, "pull", "-q", "--ff-only")
	r.push(t, "b.txt")
	commitFile(t, r.repo, "c.txt", "c\n")
	next := r.rev(t, "HEAD")
	err := g.PushCommit(ctx, r.repo, "origin", next, "main")
	if _, ok := errors.AsType[*gitx.PushRejectedError](err); !ok {
		t.Fatalf("push over a moved remote = %v, want a *PushRejectedError", err)
	}
	// Even once fetched (so git knows the remote's commit), it is still a rejection.
	r.fetch(t)
	err = g.PushCommit(ctx, r.repo, "origin", next, "main")
	if _, ok := errors.AsType[*gitx.PushRejectedError](err); !ok {
		t.Fatalf("push over a fetched moved remote = %v, want a *PushRejectedError", err)
	}
}

func TestPushCommitHookRefuses(t *testing.T) {
	r := newFFRepo(t)
	testutil.WriteFile(t, r.origin, filepath.Join("hooks", "pre-receive"), "#!/bin/sh\necho 'protected: no pushes today' >&2\nexit 1\n")
	if err := os.Chmod(filepath.Join(r.origin, "hooks", "pre-receive"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitFile(t, r.repo, "a.txt", "a\n")
	err := gitx.Git{}.PushCommit(t.Context(), r.repo, "origin", r.rev(t, "HEAD"), "main")
	if err == nil {
		t.Fatal("push past a refusing hook: want an error")
	}
	if _, ok := errors.AsType[*gitx.PushRejectedError](err); ok {
		t.Fatalf("hook refusal %v is not a rejection for a moved remote", err)
	}
	if !strings.Contains(err.Error(), "protected: no pushes today") {
		t.Fatalf("error %q lacks the hook's words", err)
	}
}
