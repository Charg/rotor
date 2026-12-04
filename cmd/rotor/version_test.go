package main

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	const rev = "0123456789abcdef0123456789abcdef01234567"
	info := func(mod string, settings ...debug.BuildSetting) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Path: "github.com/Charg/rotor", Version: mod}, Settings: settings}, true
		}
	}
	none := func() (*debug.BuildInfo, bool) { return nil, false }
	for _, tc := range []struct {
		name    string
		ldflags string
		info    func() (*debug.BuildInfo, bool)
		want    string
	}{
		{"ldflags wins", "0.3.0", info("v0.2.0", debug.BuildSetting{Key: "vcs.revision", Value: rev}), "0.3.0"},
		{"module version", "", info("v0.3.0", debug.BuildSetting{Key: "vcs.revision", Value: rev}), "v0.3.0"},
		{"revision", "", info("(devel)", debug.BuildSetting{Key: "vcs.revision", Value: rev},
			debug.BuildSetting{Key: "vcs.modified", Value: "false"}), "dev-0123456789ab"},
		{"dirty revision", "", info("(devel)", debug.BuildSetting{Key: "vcs.revision", Value: rev},
			debug.BuildSetting{Key: "vcs.modified", Value: "true"}), "dev-0123456789ab-dirty"},
		{"pseudo-version is a dev build", "", info("v0.0.0-20261204000817-0123456789ab", debug.BuildSetting{Key: "vcs.revision", Value: rev}), "dev-0123456789ab"},
		{"dirty build of a checkout", "", info("v0.0.0-20261204000817-0123456789ab+dirty", debug.BuildSetting{Key: "vcs.revision", Value: rev},
			debug.BuildSetting{Key: "vcs.modified", Value: "true"}), "dev-0123456789ab-dirty"},
		{"dirty build at a tag", "", info("v0.3.0+dirty", debug.BuildSetting{Key: "vcs.revision", Value: rev},
			debug.BuildSetting{Key: "vcs.modified", Value: "true"}), "dev-0123456789ab-dirty"},
		{"pre-release", "", info("v0.3.0-rc.1"), "v0.3.0-rc.1"},
		{"pseudo-version after a tag", "", info("v0.3.1-0.20261204000817-0123456789ab"), "dev"},
		{"devel, no vcs", "", info("(devel)"), "dev"},
		{"empty module version", "", info(""), "dev"},
		{"no build info", "", none, "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveVersion(tc.ldflags, tc.info); got != tc.want {
				t.Errorf("resolveVersion = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVersionFlag(t *testing.T) {
	old := version
	version = "1.2.3"
	t.Cleanup(func() { version = old })
	out, _, err := run(t, "--version")
	if err != nil || out != "rotor 1.2.3\n" {
		t.Fatalf("rotor --version = %q, %v", out, err)
	}
}

func TestDoctorPrintsVersion(t *testing.T) {
	old := version
	version = "1.2.3"
	t.Cleanup(func() { version = old })
	// Outside a repository some checks fail; the version still leads.
	out, _, _ := run(t, "-C", t.TempDir(), "doctor")
	if first, _, _ := strings.Cut(out, "\n"); first != "rotor 1.2.3" {
		t.Fatalf("doctor's first line = %q, want the version:\n%s", first, out)
	}
}
