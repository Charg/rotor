package doctor_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/mod"
)

func TestCheckMod(t *testing.T) {
	install := func(t *testing.T, app string) {
		if _, err := mod.Install(app, mod.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		prep        func(t *testing.T, app string)
		level       doctor.Level
		detail, fix string
	}{
		"not installed": {func(*testing.T, string) {}, doctor.Pass, "not installed", ""},
		"no app folder": {func(t *testing.T, app string) {
			if err := os.Remove(app); err != nil {
				t.Fatal(err)
			}
		}, doctor.Pass, "not installed", ""},
		"current": {install, doctor.Pass, "current", ""},
		"outdated": {func(t *testing.T, app string) {
			install(t, app)
			// Another version's record: it knew no main.js.
			if err := os.Remove(filepath.Join(mod.Dir(app), "main.js")); err != nil {
				t.Fatal(err)
			}
		}, doctor.Warn, "differs from this rotor's version", "run rotor mod install"},
		"edited": {func(t *testing.T, app string) {
			install(t, app)
			testutil.WriteFile(t, mod.Dir(app), "main.js", "mine")
		}, doctor.Warn, "was edited", "rotor mod install --force"},
		"foreign": {func(t *testing.T, app string) {
			testutil.WriteFile(t, mod.Dir(app), "main.js", "mine")
		}, doctor.Pass, "wasn't installed by rotor", ""},
	} {
		t.Run(name, func(t *testing.T) {
			app := filepath.Join(t.TempDir(), "app")
			if err := os.Mkdir(app, 0o755); err != nil {
				t.Fatal(err)
			}
			c.prep(t, app)
			r := doctor.CheckMod(app)
			if r.Name != "herdr-app mod" || r.Level != c.level || !strings.Contains(r.Detail, c.detail) || !strings.Contains(r.Fix, c.fix) || (c.fix == "") != (r.Fix == "") {
				t.Errorf("CheckMod = %+v, want %s with %q, fix %q", r, c.level, c.detail, c.fix)
			}
		})
	}
}

// doctor checks the mod outside a repository too: it is the computer's, not a project's.
func TestDoctorMod(t *testing.T) {
	app := t.TempDir()
	d := &doctor.Doctor{Dir: t.TempDir(), Socket: func() (string, error) { return "", errors.New("no core") },
		App: apptest.New(), ModApp: func() (string, error) { return app, nil }}
	var got []doctor.Result
	for _, r := range d.Run(t.Context()) {
		if r.Name == "herdr-app mod" {
			got = append(got, r)
		}
	}
	if len(got) != 1 || got[0].Level != doctor.Pass {
		t.Errorf("mod results = %+v", got)
	}
}
