package main

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// version is the release rotor was built as, set at build time with
// -ldflags "-X main.version=<v>" (just build, just release, the nix package).
var version string

// Version is the version rotor reports (--version, doctor, the board's status bar).
func Version() string { return resolveVersion(version, debug.ReadBuildInfo) }

// resolveVersion picks the version in order: the ldflags value; the main module's version when it
// is a release, as in a `go install …@v0.3.0` build; dev-<12-char revision>, -dirty when the tree
// was modified; dev. Since Go 1.24 a build in a checkout stamps the main module with a
// pseudo-version (v0.0.0-<time>-<revision>, +dirty when modified): that is a dev build too.
func resolveVersion(ldflags string, buildInfo func() (*debug.BuildInfo, bool)) string {
	if ldflags != "" {
		return ldflags
	}
	info, ok := buildInfo()
	if !ok {
		return "dev"
	}
	if v := info.Main.Version; isRelease(v) {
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

// pseudoRe matches a Go pseudo-version's <time>-<revision> suffix.
var pseudoRe = regexp.MustCompile(`\d{14}-[0-9a-f]{12}$`)

// isRelease reports whether module version v names a release: not empty, (devel), a
// pseudo-version or a build of a modified tree.
func isRelease(v string) bool {
	if v == "" || v == "(devel)" || strings.Contains(v, "+") {
		return false
	}
	return !pseudoRe.MatchString(v)
}
