package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

const trackerTOML = "[tracker]\nkey = '[A-Z][A-Z0-9]+-\\d+'\nurl = \"https://linear.app/acme/issue/{key}\"\n"

var wantTracker = config.Tracker{Key: `[A-Z][A-Z0-9]+-\d+`, URL: "https://linear.app/acme/issue/{key}"}

// TestTrackerSingleRepo: a single-repo project's rotor.toml sets [tracker].
func TestTrackerSingleRepo(t *testing.T) {
	projectHome(t)
	root := testutil.Mkdir(t, t.TempDir(), "web")
	testutil.WriteFile(t, root, config.FileName, "project = \"web\"\n"+trackerTOML)
	p, err := config.LoadProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tracker != wantTracker || p.Primary().Config.Tracker != wantTracker {
		t.Fatalf("tracker = %+v / %+v", p.Tracker, p.Primary().Config.Tracker)
	}
}

// TestTrackerProject: project.toml's [tracker] is copied into every repo's Config, and a repo's
// rotor.toml setting one is ignored.
func TestTrackerProject(t *testing.T) {
	projects, api, web := twoRepos(t)
	path := filepath.Join(projects, "shop", config.ProjectFileName)
	testutil.WriteFile(t, filepath.Join(projects, "shop"), config.ProjectFileName,
		strings.Replace(readFile(t, path), "[[repo]]", trackerTOML+"\n[[repo]]", 1))
	testutil.WriteFile(t, web, config.FileName, "[tracker]\nkey = 'X-\\d+'\nurl = \"https://x.example/{key}\"\n")
	p, err := config.LoadProject(api)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tracker != wantTracker {
		t.Fatalf("project tracker = %+v", p.Tracker)
	}
	for _, r := range p.Repos {
		if r.Config.Tracker != wantTracker {
			t.Fatalf("repo %s tracker = %+v", r.Name, r.Config.Tracker)
		}
	}
	if !slices.Contains(p.Ignored(), config.Ignored{Repo: "web", Key: "tracker", Path: filepath.Join(web, config.FileName)}) {
		t.Fatalf("Ignored = %+v, want web's tracker", p.Ignored())
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTrackerErrors(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"bad regexp":      {"[tracker]\nkey = '('\nurl = \"https://x/{key}\"\n", "tracker.key \"(\""},
		"url without key": {"[tracker]\nkey = 'X-\\d+'\nurl = \"https://x/\"\n", "must contain {key}"},
		"only key":        {"[tracker]\nkey = 'X-\\d+'\n", "both key and url"},
		"only url":        {"[tracker]\nurl = \"https://x/{key}\"\n", "both key and url"},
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
