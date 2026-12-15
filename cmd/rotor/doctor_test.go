package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/testutil"
)

// Doctor's stale worktrees check passes for a clean repository and warns for one holding an
// orphan worktree, pointing at rotor reap --stale; it removes nothing.
func TestDoctorStale(t *testing.T) {
	repo := testutil.GitRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	testutil.WriteFile(t, repo, config.FileName, "worktree_root = \""+wt+"\"\n")
	a := &app{dir: repo, stdout: io.Discard, stderr: io.Discard}
	cfg, err := a.load(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	r := doctor.CheckStale(a.doctorStale(t.Context(), cfg, nil))
	if r.Level != doctor.Pass || r.Detail != "none; terminals not checked (no herdr core)" {
		t.Errorf("clean: %+v", r)
	}

	orphan := filepath.Join(wt, "00009")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "rotor/00009-gone", orphan)
	r = doctor.CheckStale(a.doctorStale(t.Context(), cfg, nil))
	if r.Level != doctor.Warn || r.Detail != "1 orphan worktree; terminals not checked (no herdr core)" || r.Fix != doctor.StaleFix {
		t.Errorf("orphan: %+v", r)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Errorf("doctor touched the orphan: %v", err)
	}
}
