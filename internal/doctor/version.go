package doctor

import (
	"fmt"
	"strconv"
	"strings"
)

// Version is a parsed dotted version: its numbers, without any v prefix, pre-release or build
// suffix.
type Version []int

// ParseVersion pulls the first dotted version (at least two numbers) out of s. Tools announce
// themselves differently ("gh version 2.106.1 (2026-12-03)", "2.1.332 (Claude Code)",
// "hc 0.1.22", "v0.5.0"), and only the first x.y.z matters. A number inside a date doesn't count:
// only a digit that starts a number, not one after a '.', '-' or another digit, begins a version,
// and a date's "2026-12-03" has no dot. A pre-release ("-rc.1") or build ("+dirty") suffix ends
// the version.
func ParseVersion(s string) (Version, bool) {
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			continue
		}
		if i > 0 && (s[i-1] == '.' || s[i-1] == '-' || isDigit(s[i-1])) {
			continue
		}
		v, end := scanVersion(s[i:])
		if len(v) >= 2 {
			return v, true
		}
		i += end - 1
	}
	return nil, false
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// scanVersion reads a dotted number from the front of s and returns it and the bytes it read.
func scanVersion(s string) (Version, int) {
	var v Version
	i := 0
	for {
		start := i
		for i < len(s) && isDigit(s[i]) {
			i++
		}
		n, err := strconv.Atoi(s[start:i])
		if err != nil {
			return v, max(i, 1)
		}
		v = append(v, n)
		if i+1 < len(s) && s[i] == '.' && isDigit(s[i+1]) {
			i++
			continue
		}
		return v, i
	}
}

// Compare orders two versions, padding the shorter with zeroes (2.1 equals 2.1.0).
func Compare(a, b Version) int {
	for i := range max(len(a), len(b)) {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func (v Version) String() string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

// older reports whether the version in v is before the one in min. Unparseable versions are not
// older.
func older(v, min string) bool {
	a, ok := ParseVersion(v)
	b, ok2 := ParseVersion(min)
	return ok && ok2 && Compare(a, b) < 0
}

// Newer reports whether the version in latest is after the one in installed; false when either
// doesn't parse. The board uses it to show that rotor is behind.
func Newer(latest, installed string) bool { return older(installed, latest) }

// VerdictKind is how an installed version compares with its latest release.
type VerdictKind int

// Verdict kinds.
const (
	// Unknown: the lookup failed or a version couldn't be read. Not knowing isn't a finding: the
	// result's level stays as it is.
	Unknown VerdictKind = iota
	// Current: the installed version is the latest release or newer.
	Current
	// Behind: a newer release is out. A Warn, never a Fail.
	Behind
)

// Verdict is Judge's comparison of an installed version with its latest release.
type Verdict struct {
	Kind VerdictKind
	// Detail is the text that goes in the result's detail: "0.1.23 is out, this is 0.1.22",
	// "current" or "couldn't check for a newer release: <why>".
	Detail string
	// Installed and Latest are the parsed versions, when they parse.
	Installed, Latest Version
}

// Judge compares installed (a tool's version output) with the latest release, err being the
// lookup's error.
func Judge(installed string, latest Release, err error) Verdict {
	if err != nil {
		return unknown(firstLine(err.Error()))
	}
	have, ok := ParseVersion(installed)
	if !ok {
		return unknown(fmt.Sprintf("can't read the installed version from %q", firstLine(installed)))
	}
	want, ok := ParseVersion(latest.Version)
	if !ok {
		return unknown(fmt.Sprintf("can't read the latest release's version from %q", latest.Version))
	}
	v := Verdict{Installed: have, Latest: want}
	if Compare(have, want) < 0 {
		v.Kind, v.Detail = Behind, fmt.Sprintf("%s is out, this is %s", want, have)
	} else {
		v.Kind, v.Detail = Current, "current"
	}
	return v
}

func unknown(why string) Verdict {
	return Verdict{Kind: Unknown, Detail: "couldn't check for a newer release: " + why}
}
