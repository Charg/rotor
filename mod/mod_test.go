package mod_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/mod"
)

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The embedded files are exactly those of mod/rotor.
func TestFiles(t *testing.T) {
	want := map[string]string{}
	err := filepath.WalkDir(mod.Name, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		want[strings.TrimPrefix(filepath.ToSlash(p), mod.Name+"/")] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for name, b := range mod.Files() {
		got[name] = string(b)
	}
	if !maps.Equal(got, want) {
		t.Errorf("embedded %v, mod/rotor has %v (or their contents differ)", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

func TestAppDir(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	t.Setenv(mod.HomeEnv, "")
	if dir, err := mod.AppDir(); err != nil || dir != "/home/x/.config/herdr-app" {
		t.Errorf("AppDir = %q, %v", dir, err)
	}
	t.Setenv(mod.HomeEnv, "/app")
	if dir, err := mod.AppDir(); err != nil || dir != "/app" {
		t.Errorf("AppDir with %s = %q, %v", mod.HomeEnv, dir, err)
	}
}

// installed is an app folder with the mod in it.
func installed(t *testing.T) string {
	t.Helper()
	app := t.TempDir()
	if c, err := mod.Install(app, mod.Options{}); err != nil || c.State != mod.Written {
		t.Fatalf("Install = %+v, %v", c, err)
	}
	return app
}

func check(t *testing.T, app string, want mod.State) {
	t.Helper()
	if st, err := mod.Check(app); err != nil || st != want {
		t.Errorf("Check = %q, %v; want %q", st, err, want)
	}
}

// isEmbedded checks that the mod's folder holds the embedded files, and besides them only the record
// and extra.
func isEmbedded(t *testing.T, app string, extra ...string) {
	t.Helper()
	want := append(slices.Collect(maps.Keys(mod.Files())), mod.ManifestName)
	want = append(want, extra...)
	slices.Sort(want)
	var got []string
	ents, err := os.ReadDir(mod.Dir(app))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if !slices.Equal(got, want) {
		t.Errorf("mods/rotor holds %v, want %v", got, want)
	}
	for name, b := range mod.Files() {
		if got := read(t, filepath.Join(mod.Dir(app), name)); got != string(b) {
			t.Errorf("%s isn't the embedded one", name)
		}
	}
}

func TestInstallFresh(t *testing.T) {
	app := t.TempDir()
	check(t, app, mod.Missing)
	app = installed(t)
	isEmbedded(t, app)
	check(t, app, mod.Current)
}

func TestInstallTwice(t *testing.T) {
	app := installed(t)
	// What the app writes beside a mod's files isn't an edit.
	testutil.WriteFile(t, mod.Dir(app), "jsconfig.json", "{}")
	old := time.Unix(1, 0)
	for _, name := range []string{"main.js", mod.ManifestName} {
		if err := os.Chtimes(filepath.Join(mod.Dir(app), name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := mod.Install(app, mod.Options{}); err != nil || c.State != mod.Current {
		t.Fatalf("second Install = %+v, %v", c, err)
	}
	for _, name := range []string{"main.js", mod.ManifestName} {
		if fi, err := os.Stat(filepath.Join(mod.Dir(app), name)); err != nil || !fi.ModTime().Equal(old) {
			t.Errorf("second Install rewrote %s (%v)", name, err)
		}
	}
	isEmbedded(t, app, "jsconfig.json")
}

// older makes the installed mod one another version of rotor wrote, which also had dropped.js.
func older(t *testing.T, app string) {
	t.Helper()
	testutil.WriteFile(t, mod.Dir(app), "main.js", "old")
	testutil.WriteFile(t, mod.Dir(app), "dropped.js", "old")
	rec := map[string]map[string]string{"files": {}}
	for _, name := range []string{"main.js", "dropped.js", "mod.json"} {
		sum := sha256.Sum256([]byte(read(t, filepath.Join(mod.Dir(app), name))))
		rec["files"][name] = hex.EncodeToString(sum[:])
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, mod.Dir(app), mod.ManifestName, string(b))
}

func TestInstallUpdates(t *testing.T) {
	app := installed(t)
	older(t, app)
	testutil.WriteFile(t, mod.Dir(app), "jsconfig.json", "{}")
	check(t, app, mod.Outdated)
	if c, err := mod.Install(app, mod.Options{}); err != nil || c.State != mod.Updated || c.Backup != "" {
		t.Fatalf("Install = %+v, %v", c, err)
	}
	isEmbedded(t, app, "jsconfig.json")
	check(t, app, mod.Current)
}

// An Install that stopped halfway is rotor's to finish: files of both versions, or a missing one.
func TestInstallResumes(t *testing.T) {
	app := installed(t)
	older(t, app)
	testutil.WriteFile(t, mod.Dir(app), "main.js", string(mod.Files()["main.js"]))
	if err := os.Remove(filepath.Join(mod.Dir(app), "mod.json")); err != nil {
		t.Fatal(err)
	}
	check(t, app, mod.Outdated)
	if c, err := mod.Install(app, mod.Options{}); err != nil || c.State != mod.Updated {
		t.Fatalf("Install = %+v, %v", c, err)
	}
	isEmbedded(t, app)
}

func TestInstallRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		prep  func(t *testing.T) string
		state mod.State
		says  string
		// mine is the person's file, which a refusal and a backup keep.
		mine string
	}{
		"edited": {
			prep: func(t *testing.T) string {
				app := installed(t)
				testutil.WriteFile(t, mod.Dir(app), "main.js", "mine")
				return app
			},
			state: mod.Edited, says: "edited", mine: "main.js",
		},
		"edited, then dropped by rotor": {
			prep: func(t *testing.T) string {
				app := installed(t)
				older(t, app)
				testutil.WriteFile(t, mod.Dir(app), "dropped.js", "mine")
				return app
			},
			state: mod.Edited, says: "edited", mine: "dropped.js",
		},
		"foreign": {
			prep: func(t *testing.T) string {
				app := t.TempDir()
				testutil.WriteFile(t, mod.Dir(app), "main.js", "mine")
				return app
			},
			state: mod.Foreign, says: "didn't install", mine: "main.js",
		},
		"a record that names files elsewhere": {
			prep: func(t *testing.T) string {
				app := t.TempDir()
				testutil.WriteFile(t, mod.Dir(app), "main.js", "mine")
				testutil.WriteFile(t, mod.Dir(app), mod.ManifestName, `{"files": {"../../x": ""}}`)
				return app
			},
			state: mod.Foreign, says: "didn't install", mine: "main.js",
		},
	} {
		t.Run(name, func(t *testing.T) {
			app := c.prep(t)
			check(t, app, c.state)
			ch, err := mod.Install(app, mod.Options{})
			if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "--force") {
				t.Fatalf("Install = %+v, %v; want a refusal", ch, err)
			}
			if got := read(t, filepath.Join(mod.Dir(app), c.mine)); got != "mine" {
				t.Errorf("a refused Install changed %s to %q", c.mine, got)
			}

			ch, err = mod.Install(app, mod.Options{Force: true})
			if err != nil || ch.State != mod.Written {
				t.Fatalf("Install with Force = %+v, %v", ch, err)
			}
			isEmbedded(t, app)
			if rel, err := filepath.Rel(filepath.Join(app, mod.BackupDir), ch.Backup); err != nil || !filepath.IsLocal(rel) {
				t.Errorf("backup %q isn't in %s", ch.Backup, mod.BackupDir)
			}
			if got := read(t, filepath.Join(ch.Backup, c.mine)); got != "mine" {
				t.Errorf("the backup's %s = %q", c.mine, got)
			}
		})
	}
}

func TestInstallLeavesSymlink(t *testing.T) {
	app, src := t.TempDir(), t.TempDir()
	testutil.WriteFile(t, src, "main.js", "mine")
	if err := os.Mkdir(filepath.Join(app, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src, mod.Dir(app)); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		if c, err := mod.Install(app, mod.Options{Force: force}); err != nil || c.State != mod.Linked || c.Backup != "" {
			t.Errorf("Install(force %v) = %+v, %v", force, c, err)
		}
	}
	if ents, _ := os.ReadDir(src); len(ents) != 1 || read(t, filepath.Join(src, "main.js")) != "mine" {
		t.Errorf("Install wrote through the symlink: %v", ents)
	}
	check(t, app, mod.Linked)
}

func TestInstallWithoutApp(t *testing.T) {
	app := filepath.Join(t.TempDir(), "none")
	check(t, app, mod.Missing)
	if _, err := mod.Install(app, mod.Options{}); err == nil || !strings.Contains(err.Error(), "doesn't exist") || !strings.Contains(err.Error(), mod.HomeEnv) {
		t.Errorf("Install = %v", err)
	}
	if _, err := os.Stat(app); err == nil {
		t.Error("Install made the app's folder")
	}
}
