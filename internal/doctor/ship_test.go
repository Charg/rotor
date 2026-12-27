package doctor_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/testutil"
)

// shipResult runs doctor over a repo with [ship] on, after prepare has had the repo's config, and
// returns the named result.
func shipResult(t *testing.T, name string, prepare func(cfg config.Config)) doctor.Result {
	t.Helper()
	rs := runPrepared(t, setup{remote: true, gh: ghOK, toml: "[ship]\nbuild = [\"make apk\"]"}, prepare)
	for _, r := range rs {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no %q check", name)
	return doctor.Result{}
}

func TestDoctorShipWorktree(t *testing.T) {
	r := shipResult(t, "ship worktree", nil)
	if r.Level != doctor.Pass || !strings.Contains(r.Detail, "made at the first build") {
		t.Errorf("absent ship worktree: %+v", r)
	}
	r = shipResult(t, "ship worktree", func(cfg config.Config) {
		testutil.Mkdir(t, cfg.ShipWorktree())
	})
	if r.Level != doctor.Fail || !strings.Contains(r.Detail, "not a worktree") || r.Fix == "" {
		t.Errorf("a plain directory: %+v", r)
	}
	r = shipResult(t, "ship worktree", func(cfg config.Config) {
		testutil.Git(t, cfg.Root, "worktree", "add", "--detach", cfg.ShipWorktree(), "HEAD")
	})
	if r.Level != doctor.Pass || !strings.Contains(r.Detail, " at ") {
		t.Errorf("a ship worktree: %+v", r)
	}
}

func TestDoctorShipArtifacts(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	r := shipResult(t, "ship artifacts", nil)
	if r.Level != doctor.Pass {
		t.Errorf("writable: %+v", r)
	}
	r = shipResult(t, "ship artifacts", func(cfg config.Config) {
		dir := filepath.Dir(cfg.ShipArtifacts())
		testutil.Mkdir(t, dir)
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	})
	if r.Level != doctor.Fail || r.Fix == "" {
		t.Errorf("read-only: %+v", r)
	}
}
