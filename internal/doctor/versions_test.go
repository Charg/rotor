package doctor_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
)

func result(t *testing.T, rs []doctor.Result, name string) doctor.Result {
	t.Helper()
	var found []doctor.Result
	for _, r := range rs {
		if r.Name == name {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d %q results in %+v", len(found), name, rs)
	}
	return found[0]
}

// nixPaths resolves every tool's binary into the nix store.
var nixPaths = map[string]string{
	"/usr/bin/gh":        "/nix/store/aaa-gh-2.106.1/bin/gh",
	"/usr/bin/hc":        "/nix/store/bbb-herdr-core-0.1.22/bin/hc",
	"/usr/bin/herdr-app": "/nix/store/ccc-herdr-desktop-0.1.18/bin/herdr-app",
	"/usr/bin/claude":    "/nix/store/ddd-claude-code/bin/claude",
	"/run/rotor":         "/nix/store/eee-rotor-0.5.0/bin/rotor",
}

func TestDoctorVersionsBehindNix(t *testing.T) {
	rs := run(t, setup{remote: true, gh: ghOK, recipes: []string{"lint"}, toml: `verify = ["just lint"]`,
		releases: behindReleases(), exe: "/run/rotor", resolved: nixPaths,
		// Auto-updates are expected off under nix: no warning for it.
		exec: map[string]string{"/usr/bin/claude doctor": "Auto-updates: disabled (set by env: DISABLE_AUTOUPDATER)\nAuto-update channel: latest\n"}})
	for _, c := range []struct{ name, detail, fix string }{
		{"core version", "0.1.23 is out, this is 0.1.22", doctor.NixFix},
		{"herdr app", "0.1.21 is out, this is 0.1.18", doctor.NixFix},
		{"rotor version", "0.6.0 is out, this is 0.5.0", doctor.RotorNixFix},
		{"gh version", "2.108.0 is out, this is 2.106.1", doctor.NixFix},
		{"agent CLI claude", "2.1.350 is out, this is 2.1.332", doctor.NixFix},
	} {
		r := result(t, rs, c.name)
		if r.Level != doctor.Warn || !strings.Contains(r.Detail, c.detail) || r.Fix != c.fix {
			t.Errorf("%s = %+v, want warn %q fix %q", c.name, r, c.detail, c.fix)
		}
		if strings.Contains(r.Detail, "auto-update") {
			t.Errorf("%s warns about auto-updates under nix: %+v", c.name, r)
		}
	}
	// Every tool behind and nothing else wrong: doctor still passes.
	if doctor.Failed(rs) {
		t.Error("versions failed doctor")
	}
}

func TestDoctorVersionsRotorInstall(t *testing.T) {
	for _, c := range []struct {
		name string
		exe  string
		env  map[string]string
		fix  string
	}{
		{"go install, ~/go/bin", "/h/go/bin/rotor", map[string]string{"HOME": "/h"}, doctor.RotorGoFix},
		{"go install, GOBIN", "/gb/rotor", map[string]string{"HOME": "/h", "GOBIN": "/gb"}, doctor.RotorGoFix},
		{"go install, GOPATH", "/gp/bin/rotor", map[string]string{"GOPATH": "/gp"}, doctor.RotorGoFix},
		{"elsewhere", "/usr/local/bin/rotor", map[string]string{"HOME": "/h"}, doctor.RotorReleases},
	} {
		t.Run(c.name, func(t *testing.T) {
			rs := run(t, setup{releases: behindReleases(), exe: c.exe, env: c.env})
			r := result(t, rs, "rotor version")
			if r.Level != doctor.Warn || r.Fix != c.fix {
				t.Errorf("rotor version = %+v, want fix %q", r, c.fix)
			}
		})
	}
}

func TestDoctorVersionsOtherInstalls(t *testing.T) {
	rs := run(t, setup{remote: true, gh: ghOK, releases: behindReleases()})
	for name, fix := range map[string]string{
		"gh version":       "https://github.com/cli/cli/releases/latest",
		"core version":     "update herdr (https://releases.herdr.dev/core/latest.json)",
		"herdr app":        "update herdr (https://releases.herdr.dev/app/latest.json)",
		"agent CLI claude": "run `claude update`",
	} {
		r := result(t, rs, name)
		if r.Level != doctor.Warn || !strings.HasPrefix(r.Fix, fix) {
			t.Errorf("%s = %+v, want fix %q", name, r, fix)
		}
	}
}

func TestDoctorVersionsLookupFailed(t *testing.T) {
	rs := run(t, setup{remote: true, gh: ghOK, releases: &fakeReleases{err: errors.New("dial tcp: i/o timeout")}})
	for _, name := range []string{"core version", "herdr app", "rotor version", "gh version", "agent CLI claude"} {
		r := result(t, rs, name)
		if r.Level != doctor.Pass || !strings.Contains(r.Detail, "couldn't check for a newer release: dial tcp: i/o timeout") {
			t.Errorf("%s = %+v, want pass with the note", name, r)
		}
	}
	// A failed lookup leaves a warning a warning.
	rs = run(t, setup{core: fakeCore{hello: hc18()}, releases: &fakeReleases{err: errors.New("offline")}})
	if r := result(t, rs, "core version"); r.Level != doctor.Warn || r.Fix != "update herdr" {
		t.Errorf("core version = %+v", r)
	}
}

func TestDoctorVersionsDevBuild(t *testing.T) {
	f := behindReleases()
	rs := run(t, setup{version: "dev-0123456789ab-dirty", releases: f})
	r := result(t, rs, "rotor version")
	if r.Level != doctor.Pass || !strings.Contains(r.Detail, doctor.DevBuildDetail) {
		t.Errorf("rotor version = %+v", r)
	}
}

func TestDoctorVersionsCoreBelowTestedAndBehind(t *testing.T) {
	rs := run(t, setup{core: fakeCore{hello: hc18()}, releases: behindReleases()})
	r := result(t, rs, "core version")
	if r.Level != doctor.Warn || !strings.Contains(r.Detail, "older than the oldest tested") ||
		!strings.Contains(r.Detail, "0.1.23 is out, this is 0.1.18") {
		t.Errorf("core version = %+v", r)
	}
}

func TestDoctorVersionsAppNeedsNewerCore(t *testing.T) {
	f := behindReleases()
	f.answers["herdr:app"] = doctor.Release{Version: "0.1.21", CoreMin: "0.1.23"}
	rs := run(t, setup{releases: f})
	r := result(t, rs, "herdr app")
	if r.Level != doctor.Warn || !strings.HasPrefix(r.Fix, "update herdr-core to 0.1.23 or newer first") {
		t.Errorf("herdr app = %+v", r)
	}
	// A current app says nothing about the core.
	f.answers["herdr:app"] = doctor.Release{Version: "0.1.18", CoreMin: "0.1.23"}
	rs = run(t, setup{releases: f})
	if r := result(t, rs, "herdr app"); r.Level != doctor.Pass {
		t.Errorf("current app = %+v", r)
	}
}

func TestDoctorVersionsClaudeAutoUpdates(t *testing.T) {
	disabled := map[string]string{"/usr/bin/claude doctor": "Auto-updates: disabled (set by env: DISABLE_AUTOUPDATER)\nAuto-update channel: latest\n"}
	// Outside nix, current but auto-updates off: a warning.
	rs := run(t, setup{exec: disabled})
	r := result(t, rs, "agent CLI claude")
	if r.Level != doctor.Warn || r.Fix != doctor.AutoUpdateFix || !strings.Contains(r.Detail, "current") {
		t.Errorf("auto-updates off = %+v", r)
	}
	// Under nix: none.
	rs = run(t, setup{exec: disabled, resolved: nixPaths})
	if r := result(t, rs, "agent CLI claude"); r.Level != doctor.Pass {
		t.Errorf("nix, auto-updates off = %+v", r)
	}
}

func TestDoctorVersionsClaudeChannel(t *testing.T) {
	f := currentReleases()
	f.answers["npm:@anthropic-ai/claude-code@stable"] = doctor.Release{Version: "2.1.340"}
	rs := run(t, setup{releases: f, exec: map[string]string{"/usr/bin/claude doctor": "Auto-updates: enabled\nAuto-update channel: stable\n"}})
	if r := result(t, rs, "agent CLI claude"); r.Level != doctor.Warn || !strings.Contains(r.Detail, "2.1.340 is out") {
		t.Errorf("stable channel = %+v", r)
	}
	// claude doctor unreadable: the latest tag.
	rs = run(t, setup{releases: currentReleases(), exec: map[string]string{"/usr/bin/claude doctor": "boom"}})
	if r := result(t, rs, "agent CLI claude"); r.Level != doctor.Pass || !strings.Contains(r.Detail, "current") {
		t.Errorf("no channel = %+v", r)
	}
}

// One program used by several roles is checked once, naming them all; another program is listed
// without a verdict.
func TestDoctorVersionsAgentOnce(t *testing.T) {
	rs := run(t, setup{toml: "[review]\nenabled = false\n[planner]\ncommand = [\"codex\"]",
		exec: map[string]string{"/usr/bin/codex --version": "codex-cli 0.98.0"}})
	r := result(t, rs, "agent CLI claude")
	if !strings.Contains(r.Detail, "used by worker, grader, mgmt;") {
		t.Errorf("agent CLI claude = %+v", r)
	}
	r = result(t, rs, "agent CLI codex")
	if r.Level != doctor.Pass || r.Detail != "0.98.0, used by planner, director; not compared" {
		t.Errorf("agent CLI codex = %+v", r)
	}
}

// A program only the dev shell has is read through nix develop -c.
func TestDoctorVersionsAgentInDevShell(t *testing.T) {
	rs := run(t, setup{toml: "[review]\nenabled = false\n[planner]\ncommand = [\"nix\", \"develop\", \"-c\", \"codex\"]",
		missing: []string{"codex"},
		exec:    map[string]string{"nix develop -c codex --version": "codex-cli 0.98.0"}})
	if r := result(t, rs, "agent CLI codex"); r.Detail != "0.98.0, used by planner, director; not compared" {
		t.Errorf("agent CLI codex = %+v", r)
	}
}

// panicReleases fails the test on any lookup.
type panicReleases struct{ t *testing.T }

func (p panicReleases) Latest(_ context.Context, s doctor.Source) (doctor.Release, error) {
	p.t.Errorf("offline doctor looked up %s", s.Key())
	return doctor.Release{}, errors.New("no")
}

func TestDoctorVersionsOffline(t *testing.T) {
	c := &doctor.Cache{Inner: panicReleases{t}, Path: filepath.Join(t.TempDir(), "releases.json"), Mode: doctor.Offline}
	rs := run(t, setup{remote: true, gh: ghOK, releases: c})
	if r := result(t, rs, "rotor version"); r.Level != doctor.Pass || !strings.Contains(r.Detail, doctor.ErrNotCached.Error()) {
		t.Errorf("rotor version = %+v", r)
	}
}

func hc18() hc.Hello { return hc.Hello{Version: "0.1.18"} }
