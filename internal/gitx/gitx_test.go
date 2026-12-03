package gitx_test

import (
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
