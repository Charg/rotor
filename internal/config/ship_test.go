package config_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

func TestShipDefaultOff(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, "verify = [\"just test\"]\n")
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Ship.Enabled() || cfg.Ship.Build != nil || cfg.Ship.Deliver != nil {
		t.Fatalf("ship = %+v, want off", cfg.Ship)
	}
	if cfg.Ship.Timeout != 30*time.Minute || cfg.Ship.Keep != 5 {
		t.Fatalf("ship timeout, keep = %s, %d; want the defaults", cfg.Ship.Timeout, cfg.Ship.Keep)
	}
	// An empty section is off too.
	testutil.WriteFile(t, root, config.FileName, "[ship]\n")
	if cfg, err = config.Load(root); err != nil || cfg.Ship.Enabled() {
		t.Fatalf("empty [ship]: %+v, %v", cfg.Ship, err)
	}
}

func TestShipLoads(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, `
[ship]
build = ["just apk"]
deliver = ["tailscale file cp $ROTOR_ARTIFACTS/*.apk my-phone:"]
when = ["app/**"]
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Ship
	if !s.Enabled() || !slices.Equal(s.Build, []string{"just apk"}) || len(s.Deliver) != 1 || !slices.Equal(s.When, []string{"app/**"}) {
		t.Fatalf("ship = %+v", s)
	}
	if s.Timeout != 30*time.Minute || s.Keep != 5 {
		t.Fatalf("timeout, keep = %s, %d; want 30m, 5", s.Timeout, s.Keep)
	}
	testutil.WriteFile(t, root, config.FileName, "[ship]\nbuild = [\"make\"]\ntimeout = \"1h\"\nkeep = 2\n")
	if cfg, err = config.Load(root); err != nil || cfg.Ship.Timeout != time.Hour || cfg.Ship.Keep != 2 || cfg.Ship.Deliver != nil {
		t.Fatalf("ship = %+v, %v", cfg.Ship, err)
	}
	if got, want := cfg.ShipArtifacts(), filepath.Join(cfg.Data, "state", "artifacts", cfg.Repo, "ship"); got != want {
		t.Errorf("ShipArtifacts = %s, want %s", got, want)
	}
	if got, want := cfg.ShipWorktree(), filepath.Join(cfg.WorktreeDir(), "ship"); got != want {
		t.Errorf("ShipWorktree = %s, want %s", got, want)
	}
}

func TestShipErrors(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"deliver without build": {"[ship]\ndeliver = [\"cp\"]\n", "ship.deliver: needs ship.build"},
		"keep 0":                {"[ship]\nbuild = [\"make\"]\nkeep = 0\n", "ship.keep 0: must be at least 1"},
		"timeout 0":             {"[ship]\nbuild = [\"make\"]\ntimeout = \"0s\"\n", "ship.timeout 0s: must be positive"},
		"empty command":         {"[ship]\nbuild = [\" \"]\n", "ship.build: an empty command"},
		"bad when glob":         {"[ship]\nbuild = [\"make\"]\nwhen = [\"app/[x\"]\n", `ship.when "app/[x"`},
		"unknown key":           {"[ship]\nbuild = [\"make\"]\nbiuld = 1\n", "unknown keys: ship.biuld"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			testutil.WriteFile(t, root, config.FileName, tc.body)
			_, err := config.Load(root)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// Each repo of a project has its own [ship], its own worktree and its own artifacts.
func TestShipPerRepo(t *testing.T) {
	_, api, web := twoRepos(t)
	testutil.WriteFile(t, web, config.FileName, "[ship]\nbuild = [\"npm run build\"]\nkeep = 3\n")
	p, err := config.LoadProject(api)
	if err != nil {
		t.Fatal(err)
	}
	a, err := p.Primary().Config.ForRepo("api")
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.ForRepo("web")
	if err != nil {
		t.Fatal(err)
	}
	if a.Ship.Enabled() || !w.Ship.Enabled() || w.Ship.Keep != 3 || a.Ship.Keep != 5 {
		t.Fatalf("api ship = %+v, web ship = %+v", a.Ship, w.Ship)
	}
	if a.ShipWorktree() == w.ShipWorktree() || filepath.Base(w.ShipWorktree()) != "ship-web" {
		t.Errorf("ship worktrees api %s, web %s; want each its own", a.ShipWorktree(), w.ShipWorktree())
	}
	if a.ShipArtifacts() == w.ShipArtifacts() || !strings.HasSuffix(w.ShipArtifacts(), filepath.Join("artifacts", "web", "ship")) {
		t.Errorf("ship artifacts api %s, web %s", a.ShipArtifacts(), w.ShipArtifacts())
	}
}
