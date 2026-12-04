package main

import "runtime/debug"

// version is the release rotor was built as, set at build time with
// -ldflags "-X main.version=<v>" (just build, just release, the nix package).
var version string

// Version is the version rotor reports (--version, doctor, the board header).
func Version() string { return resolveVersion(version, debug.ReadBuildInfo) }

// resolveVersion picks the version in order: the ldflags value; the main module's version when it
// isn't (devel), as in a `go install …@v0.3.0` build; dev-<12-char revision>, -dirty when the tree
// was modified; dev.
func resolveVersion(ldflags string, buildInfo func() (*debug.BuildInfo, bool)) string {
	if ldflags != "" {
		return ldflags
	}
	info, ok := buildInfo()
	if !ok {
		return "dev"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	v := "dev-" + rev[:min(12, len(rev))]
	if dirty {
		v += "-dirty"
	}
	return v
}
