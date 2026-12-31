package mod_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/mod"
)

// tree is everything under root by path: a file's mode and content, a link's target.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		body := ""
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			if body, err = os.Readlink(p); err != nil {
				return err
			}
		case d.Type().IsRegular():
			body = read(t, p)
		}
		rel, err := filepath.Rel(root, p)
		out[rel] = fi.Mode().String() + " " + body
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// neighbours puts another mod and an earlier backup in app.
func neighbours(t *testing.T, app string) {
	t.Helper()
	testutil.WriteFile(t, app, "mods/other/main.js", "other")
	testutil.WriteFile(t, app, mod.BackupDir+"/20260101-000000-1/rotor/main.js", "older edit")
}

func TestUninstall(t *testing.T) {
	for name, prep := range map[string]func(t *testing.T, app string){
		"this version":  func(*testing.T, string) {},
		"older version": older,
		"with the app's type files": func(t *testing.T, app string) {
			testutil.WriteFile(t, mod.Dir(app), "gpui-kit.d.ts", "types")
			testutil.WriteFile(t, mod.Dir(app), "jsconfig.json", "{}")
		},
		"interrupted update": func(t *testing.T, app string) {
			older(t, app)
			for _, name := range []string{"mod.json", "dropped.js"} {
				if err := os.Remove(filepath.Join(mod.Dir(app), name)); err != nil {
					t.Fatal(err)
				}
			}
		},
		"interrupted first install": func(t *testing.T, app string) {
			testutil.WriteFile(t, mod.Dir(app), mod.ManifestName, "{\"files\": {}}")
			if err := os.Remove(filepath.Join(mod.Dir(app), "main.js")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			app := t.TempDir()
			neighbours(t, app)
			want := tree(t, app)
			if _, err := mod.Install(app, mod.Options{}); err != nil {
				t.Fatal(err)
			}
			prep(t, app)
			if c, err := mod.Uninstall(app, mod.Options{}); err != nil || c.State != mod.Removed || c.Backup != "" {
				t.Fatalf("Uninstall = %+v, %v", c, err)
			}
			if got := tree(t, app); !maps.Equal(got, want) {
				t.Errorf("the app's folder holds %v, want %v", got, want)
			}
			if c, err := mod.Uninstall(app, mod.Options{}); err != nil || c.State != mod.Missing {
				t.Errorf("second Uninstall = %+v, %v", c, err)
			}
		})
	}
}

func TestUninstallMissing(t *testing.T) {
	root := t.TempDir()
	for _, app := range []string{root, filepath.Join(root, "none")} {
		for _, force := range []bool{false, true} {
			if c, err := mod.Uninstall(app, mod.Options{Force: force}); err != nil || c.State != mod.Missing {
				t.Errorf("Uninstall(%s, force %v) = %+v, %v", app, force, c, err)
			}
		}
	}
	if got := tree(t, root); len(got) != 1 {
		t.Errorf("Uninstall wrote %v", got)
	}
}

// A folder with something of the person's is refused untouched, and Force moves it whole.
func TestUninstallRefusesEdited(t *testing.T) {
	for name, c := range map[string]struct {
		prep func(t *testing.T, app string)
		says string
	}{
		"edited file": {
			prep: func(t *testing.T, app string) { testutil.WriteFile(t, mod.Dir(app), "main.js", "mine") },
			says: "edited",
		},
		"unknown file": {
			prep: func(t *testing.T, app string) { testutil.WriteFile(t, mod.Dir(app), "notes.md", "mine") },
			says: "notes.md",
		},
		"unknown file in an older version": {
			prep: func(t *testing.T, app string) {
				older(t, app)
				testutil.WriteFile(t, mod.Dir(app), "notes.md", "mine")
			},
			says: "notes.md",
		},
		"unknown folder": {
			prep: func(t *testing.T, app string) { testutil.WriteFile(t, mod.Dir(app), "lib/a.js", "mine") },
			says: "lib",
		},
		"folder named as a type file": {
			prep: func(t *testing.T, app string) { testutil.WriteFile(t, mod.Dir(app), "jsconfig.json/a", "mine") },
			says: "jsconfig.json",
		},
	} {
		t.Run(name, func(t *testing.T) {
			app := installed(t)
			neighbours(t, app)
			c.prep(t, app)
			before, folder := tree(t, app), tree(t, mod.Dir(app))
			ch, err := mod.Uninstall(app, mod.Options{})
			if err == nil || ch.State != mod.Edited || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "--force") {
				t.Fatalf("Uninstall = %+v, %v; want a refusal", ch, err)
			}
			if got := tree(t, app); !maps.Equal(got, before) {
				t.Errorf("a refused Uninstall left %v, want %v", got, before)
			}

			ch, err = mod.Uninstall(app, mod.Options{Force: true})
			if err != nil || ch.State != mod.Removed {
				t.Fatalf("Uninstall with Force = %+v, %v", ch, err)
			}
			check(t, app, mod.Missing)
			if rel, err := filepath.Rel(filepath.Join(app, mod.BackupDir), ch.Backup); err != nil || !filepath.IsLocal(rel) {
				t.Fatalf("backup %q isn't in %s", ch.Backup, mod.BackupDir)
			}
			if got := tree(t, ch.Backup); !maps.Equal(got, folder) {
				t.Errorf("the backup holds %v, want %v", got, folder)
			}
			after := tree(t, app)
			for p, want := range before {
				if p != "mods/rotor" && !strings.HasPrefix(p, "mods/rotor/") && after[p] != want {
					t.Errorf("%s = %q, want %q", p, after[p], want)
				}
			}
		})
	}
}

// What rotor didn't install is refused untouched, also with Force.
func TestUninstallAlwaysRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		prep  func(t *testing.T, app, src string)
		state mod.State
		says  string
	}{
		"foreign": {
			prep:  func(t *testing.T, app, _ string) { testutil.WriteFile(t, mod.Dir(app), "main.js", "mine") },
			state: mod.Foreign, says: "didn't install",
		},
		"symlink to an installed copy": {
			prep: func(t *testing.T, app, src string) {
				if _, err := mod.Install(src, mod.Options{}); err != nil {
					t.Fatal(err)
				}
				testutil.Mkdir(t, app, "mods")
				if err := os.Symlink(mod.Dir(src), mod.Dir(app)); err != nil {
					t.Fatal(err)
				}
			},
			state: mod.Linked, says: "remove the link by hand",
		},
	} {
		t.Run(name, func(t *testing.T) {
			app, src := t.TempDir(), t.TempDir()
			c.prep(t, app, src)
			before, target := tree(t, app), tree(t, src)
			for _, force := range []bool{false, true} {
				ch, err := mod.Uninstall(app, mod.Options{Force: force})
				if err == nil || ch.State != c.state || ch.Backup != "" ||
					!strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), mod.Dir(app)) || strings.Contains(err.Error(), "--force") {
					t.Errorf("Uninstall(force %v) = %+v, %v; want a refusal", force, ch, err)
				}
				if got := tree(t, app); !maps.Equal(got, before) {
					t.Errorf("a refused Uninstall left %v, want %v", got, before)
				}
				if got := tree(t, src); !maps.Equal(got, target) {
					t.Errorf("a refused Uninstall left the link's target %v, want %v", got, target)
				}
			}
		})
	}
}
