package config_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

const slotsTOML = "[slots]\nmin = 1\nmax = 4\nbusy = \"docker compose -p x-$ROTOR_SLOT ps -q | grep -q .\"\n"

var wantSlots = config.Slots{Min: 1, Max: 4, Busy: "docker compose -p x-$ROTOR_SLOT ps -q | grep -q ."}

func TestSlotsSingleRepo(t *testing.T) {
	projectHome(t)
	root := testutil.Mkdir(t, t.TempDir(), "web")
	testutil.WriteFile(t, root, config.FileName, "project = \"web\"\n"+slotsTOML)
	p, err := config.LoadProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Slots != wantSlots || p.Primary().Config.Slots != wantSlots {
		t.Fatalf("slots = %+v / %+v", p.Slots, p.Primary().Config.Slots)
	}
	if !wantSlots.Enabled() || wantSlots.Count() != 4 {
		t.Fatalf("Enabled/Count = %v/%d", wantSlots.Enabled(), wantSlots.Count())
	}
}

func TestSlotsDefaultOff(t *testing.T) {
	projectHome(t)
	root := testutil.Mkdir(t, t.TempDir(), "web")
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Slots.Enabled() || cfg.Slots.Count() != 0 {
		t.Fatalf("default slots = %+v", cfg.Slots)
	}
}

// TestSlotsProject: project.toml's [slots] reaches every repo's Config, and a repo's rotor.toml
// setting one is ignored.
func TestSlotsProject(t *testing.T) {
	projects, api, web := twoRepos(t)
	path := filepath.Join(projects, "shop", config.ProjectFileName)
	testutil.WriteFile(t, filepath.Join(projects, "shop"), config.ProjectFileName,
		strings.Replace(readFile(t, path), "[[repo]]", slotsTOML+"\n[[repo]]", 1))
	testutil.WriteFile(t, web, config.FileName, "[slots]\nmin = 7\nmax = 9\n")
	p, err := config.LoadProject(api)
	if err != nil {
		t.Fatal(err)
	}
	if p.Slots != wantSlots {
		t.Fatalf("project slots = %+v", p.Slots)
	}
	for _, r := range p.Repos {
		if r.Config.Slots != wantSlots {
			t.Fatalf("repo %s slots = %+v", r.Name, r.Config.Slots)
		}
	}
	if !slices.Contains(p.Ignored(), config.Ignored{Repo: "web", Key: "slots", Path: filepath.Join(web, config.FileName)}) {
		t.Fatalf("Ignored = %+v, want web's slots", p.Ignored())
	}
}

func TestSlotsErrors(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"inverted":    {"[slots]\nmin = 5\nmax = 2\n", "slots.max 2: must be at least slots.min (5)"},
		"zero min":    {"[slots]\nmin = 0\nmax = 2\n", "slots.min 0: must be at least 1"},
		"busy alone":  {"[slots]\nbusy = \"true\"\n", "slots.min 0"},
		"blank busy":  {"[slots]\nmin = 1\nmax = 2\nbusy = \"  \"\n", "slots.busy"},
		"unknown key": {"[slots]\nmin = 1\nmax = 2\nports = 10\n", "unknown keys: slots.ports"},
	} {
		t.Run(name, func(t *testing.T) {
			projectHome(t)
			root := testutil.Mkdir(t, t.TempDir(), "web")
			testutil.WriteFile(t, root, config.FileName, tc.body)
			if _, err := config.Load(root); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load: err = %v, want %q", err, tc.want)
			}
			projects := projectHome(t)
			dir := filepath.Join(projects, "p")
			testutil.Mkdir(t, dir, "r")
			testutil.WriteFile(t, dir, config.ProjectFileName, tc.body+"[[repo]]\nname = \"r\"\npath = \"r\"\n")
			t.Setenv("ROTOR_PROJECT", "p")
			if _, err := config.LoadProject(filepath.Join(dir, "r")); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadProject: err = %v, want %q", err, tc.want)
			}
		})
	}
}
