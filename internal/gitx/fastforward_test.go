package gitx_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/testutil"
)

// ffRepo is a main checkout with a bare origin and a second clone that pushes to it.
type ffRepo struct {
	repo, origin, other string
}

func newFFRepo(t *testing.T) ffRepo {
	t.Helper()
	repo := testutil.GitRepo(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, repo, "init", "-q", "--bare", origin)
	testutil.Git(t, repo, "remote", "add", "origin", origin)
	testutil.Git(t, repo, "push", "-q", "-u", "origin", "main")
	testutil.Git(t, repo, "fetch", "-q", "origin")
	other := filepath.Join(t.TempDir(), "other")
	testutil.Git(t, repo, "clone", "-q", "-b", "main", origin, other)
	return ffRepo{repo: repo, origin: origin, other: other}
}

// push commits file to origin/main from the second clone.
func (r ffRepo) push(t *testing.T, file string) {
	t.Helper()
	testutil.WriteFile(t, r.other, file, file+" from origin\n")
	testutil.Git(t, r.other, "add", file)
	testutil.Git(t, r.other, "commit", "-q", "-m", file)
	testutil.Git(t, r.other, "push", "-q", "origin", "main")
}

func (r ffRepo) fetch(t *testing.T) {
	t.Helper()
	testutil.Git(t, r.repo, "fetch", "-q", "origin")
}

func (r ffRepo) ff(t *testing.T) gitx.FastForwardResult {
	t.Helper()
	res, err := gitx.Git{}.FastForward(t.Context(), r.repo, "origin", "main")
	if err != nil {
		t.Fatalf("FastForward: %v", err)
	}
	return res
}

func (r ffRepo) rev(t *testing.T, ref string) string {
	t.Helper()
	return testutil.Git(t, r.repo, "rev-parse", ref)
}

func wantSkipped(t *testing.T, res gitx.FastForwardResult, reason string) {
	t.Helper()
	if res.Updated || !strings.Contains(res.Skipped, reason) {
		t.Fatalf("result %+v, want skipped for %q", res, reason)
	}
	if s := res.String(); !strings.HasPrefix(s, "main not fast-forwarded, ") || !strings.Contains(s, reason) {
		t.Fatalf("String() = %q", s)
	}
}

func TestFastForwardNotCheckedOut(t *testing.T) {
	r := newFFRepo(t)
	testutil.Git(t, r.repo, "checkout", "-q", "-b", "side")
	old := r.rev(t, "main")
	r.push(t, "a.txt")
	r.push(t, "b.txt")
	r.fetch(t)

	res := r.ff(t)
	tip := r.rev(t, "origin/main")
	if !res.Updated || res.Old != old || res.New != tip || res.Behind != 2 || res.Skipped != "" {
		t.Fatalf("result %+v", res)
	}
	if got := r.rev(t, "refs/heads/main"); got != tip {
		t.Fatalf("main at %s, want %s", got, tip)
	}
	want := "main fast-forwarded " + old[:7] + " → " + tip[:7] + " (2 commits)"
	if s := res.String(); s != want {
		t.Fatalf("String() = %q, want %q", s, want)
	}
	if res := r.ff(t); res.Updated || res.String() != "" {
		t.Fatalf("second FastForward = %+v, want up to date", res)
	}
}

func TestFastForwardCheckedOutClean(t *testing.T) {
	r := newFFRepo(t)
	r.push(t, "a.txt")
	r.fetch(t)

	res := r.ff(t)
	if !res.Updated || res.Behind != 1 {
		t.Fatalf("result %+v", res)
	}
	if got, want := r.rev(t, "main"), r.rev(t, "origin/main"); got != want {
		t.Fatalf("main at %s, want %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(r.repo, "a.txt")); err != nil {
		t.Fatalf("work tree not updated: %v", err)
	}
	if !strings.HasSuffix(res.String(), "(1 commit)") {
		t.Fatalf("String() = %q", res.String())
	}
}

func TestFastForwardCheckedOutDirty(t *testing.T) {
	r := newFFRepo(t)
	testutil.WriteFile(t, r.repo, "mine.txt", "v1\n")
	testutil.Git(t, r.repo, "add", "mine.txt")
	testutil.Git(t, r.repo, "commit", "-q", "-m", "mine")
	testutil.Git(t, r.repo, "push", "-q", "origin", "main")
	testutil.Git(t, r.other, "pull", "-q", "origin", "main")
	r.push(t, "a.txt")
	r.fetch(t)
	testutil.WriteFile(t, r.repo, "mine.txt", "edited\n")
	old := r.rev(t, "main")

	res := r.ff(t)
	wantSkipped(t, res, "uncommitted changes in the main checkout")
	if !strings.Contains(res.String(), "1 behind origin/main") {
		t.Fatalf("String() = %q", res.String())
	}
	if got := r.rev(t, "main"); got != old {
		t.Fatal("main moved")
	}
	if b, _ := os.ReadFile(filepath.Join(r.repo, "mine.txt")); string(b) != "edited\n" {
		t.Fatalf("mine.txt = %q", b)
	}
}

func TestFastForwardUntrackedInTheWay(t *testing.T) {
	r := newFFRepo(t)
	r.push(t, "a.txt")
	r.fetch(t)
	testutil.WriteFile(t, r.repo, "a.txt", "mine\n")
	old := r.rev(t, "main")

	res := r.ff(t)
	wantSkipped(t, res, "untracked")
	if got := r.rev(t, "main"); got != old {
		t.Fatal("main moved")
	}
	if b, _ := os.ReadFile(filepath.Join(r.repo, "a.txt")); string(b) != "mine\n" {
		t.Fatalf("a.txt = %q", b)
	}
}

func TestFastForwardCheckedOutElsewhere(t *testing.T) {
	r := newFFRepo(t)
	testutil.Git(t, r.repo, "checkout", "-q", "-b", "side")
	wt := filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, r.repo, "worktree", "add", "-q", wt, "main")
	wt, _ = filepath.EvalSymlinks(wt)
	r.push(t, "a.txt")
	r.fetch(t)
	old := r.rev(t, "main")

	wantSkipped(t, r.ff(t), "checked out in "+wt)
	if got := r.rev(t, "main"); got != old {
		t.Fatal("main moved")
	}
}

func TestFastForwardDiverged(t *testing.T) {
	r := newFFRepo(t)
	testutil.Git(t, r.repo, "commit", "-q", "--allow-empty", "-m", "local")
	r.push(t, "a.txt")
	r.fetch(t)
	old := r.rev(t, "main")

	res := r.ff(t)
	wantSkipped(t, res, "diverged: 1 local commit not on origin/main")
	if res.Behind != 1 {
		t.Fatalf("behind %d", res.Behind)
	}
	if got := r.rev(t, "main"); got != old {
		t.Fatal("main moved")
	}
}

func TestFastForwardUpToDate(t *testing.T) {
	r := newFFRepo(t)
	if res := r.ff(t); res.Updated || res.Skipped != "" || res.String() != "" {
		t.Fatalf("level with origin: %+v", res)
	}
	// Ahead of the remote is up to date too.
	testutil.Git(t, r.repo, "commit", "-q", "--allow-empty", "-m", "local")
	if res := r.ff(t); res.Updated || res.Skipped != "" || res.String() != "" {
		t.Fatalf("ahead of origin: %+v", res)
	}
	// FastForward never fetches: origin moved on, but origin/main stays where the last fetch left it.
	before := r.rev(t, "origin/main")
	r.push(t, "a.txt")
	r.ff(t)
	if got := r.rev(t, "origin/main"); got != before {
		t.Fatal("FastForward fetched")
	}
}

func TestFastForwardNoRemoteRef(t *testing.T) {
	repo := testutil.GitRepo(t)
	res, err := gitx.Git{}.FastForward(t.Context(), repo, "origin", "main")
	if err != nil || res != (gitx.FastForwardResult{}) || res.String() != "" {
		t.Fatalf("no remote ref = %+v, %v", res, err)
	}
	res, err = gitx.Git{}.FastForward(t.Context(), repo, "origin", "nope")
	if err != nil || res.String() != "" {
		t.Fatalf("no local branch = %+v, %v", res, err)
	}
}
