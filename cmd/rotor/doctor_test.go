package main

import (
	"errors"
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

// doctor --offline, or ROTOR_NO_UPDATE_CHECK=1, looks releases up in the cache only.
func TestDoctorReleasesOffline(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv(doctor.NoUpdateCheckEnv, "")
	c, ok := doctorReleases(doctor.ResolveMode(false, true)).(*doctor.Cache)
	if !ok || c.Mode != doctor.Offline || c.Path != filepath.Join(os.Getenv("XDG_CACHE_HOME"), "rotor", "releases.json") {
		t.Fatalf("offline releases = %+v", c)
	}
	if _, err := c.Latest(t.Context(), doctor.RotorSource); !errors.Is(err, doctor.ErrNotCached) {
		t.Errorf("offline lookup with an empty cache: %v", err)
	}
	t.Setenv(doctor.NoUpdateCheckEnv, "1")
	if c := doctorReleases(doctor.ResolveMode(true, false)).(*doctor.Cache); c.Mode != doctor.Offline {
		t.Errorf("ROTOR_NO_UPDATE_CHECK=1: mode %v", c.Mode)
	}
}
