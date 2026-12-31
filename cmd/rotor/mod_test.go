package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/mod"
)

// rotor mod install says where the mod went, that it runs rotor commands and how to open it, and
// works outside a repository. What it does to the folder is tested in package mod.
func TestModInstall(t *testing.T) {
	app := t.TempDir()
	t.Setenv(mod.HomeEnv, app)
	install := func(args ...string) (string, error) {
		out, _, err := run(t, append([]string{"-C", t.TempDir(), "mod", "install"}, args...)...)
		return out, err
	}
	wants := func(out string, err error, phrases ...string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range phrases {
			if !strings.Contains(out, p) {
				t.Errorf("output lacks %q:\n%s", p, out)
			}
		}
	}

	out, err := install()
	wants(out, err, "wrote the rotor mod to "+mod.Dir(app), "runs rotor commands", "\"Rotor board\"", "board's tab still has to run")
	out, err = install()
	wants(out, err, "is current")

	testutil.WriteFile(t, mod.Dir(app), "main.js", "mine")
	if out, err := install(); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("an edited mod was installed over: %q, %v", out, err)
	}
	out, err = install("--force")
	wants(out, err, "moved the mod that was there to "+filepath.Join(app, mod.BackupDir), "wrote the rotor mod")

	if err := os.Rename(mod.Dir(app), filepath.Join(app, "src")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(app, "src"), mod.Dir(app)); err != nil {
		t.Fatal(err)
	}
	out, err = install()
	wants(out, err, "symlink, left alone")

	t.Setenv(mod.HomeEnv, filepath.Join(app, "none"))
	if _, err := install(); err == nil || !strings.Contains(err.Error(), "doesn't exist") {
		t.Errorf("without the app's folder: %v", err)
	}
}
