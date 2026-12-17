package doctor_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/doctor"
)

func TestParseVersion(t *testing.T) {
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"gh version 2.106.1 (2026-12-03)", "2.106.1", true},
		{"gh version 2.106.1 (2026-12-03)\nhttps://github.com/cli/cli/releases/tag/v2.106.1", "2.106.1", true},
		{"2.1.332 (Claude Code)", "2.1.332", true},
		{"hc 0.1.22", "0.1.22", true},
		{"v0.5.0", "0.5.0", true},
		{"0.1.22", "0.1.22", true},
		{"v0.6.0-rc.1", "0.6.0", true},
		{"v0.5.0+dirty", "0.5.0", true},
		{"rotor 0.5.0-3-gabcdef-dirty", "0.5.0", true},
		{"built 2026-12-03", "", false},
		{"released 2026-12-03, version 1.2", "1.2", true},
		{"dev-0123456789ab", "", false},
		{"dev", "", false},
		{"", "", false},
	} {
		got, ok := doctor.ParseVersion(c.in)
		if ok != c.ok || (ok && got.String() != c.want) {
			t.Errorf("ParseVersion(%q) = %v, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.1.22", "0.1.23", -1},
		{"0.10.0", "0.9.9", 1},
		{"2.1", "2.1.0", 0},
		{"v0.5.0", "0.5.0", 0},
	} {
		a, _ := doctor.ParseVersion(c.a)
		b, _ := doctor.ParseVersion(c.b)
		if got := doctor.Compare(a, b); got != c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, installed string
		want              bool
	}{
		{"v0.6.0", "0.5.0", true},
		{"v0.5.0", "0.5.0", false},
		{"v0.5.0", "0.6.0", false},
		{"", "0.5.0", false},
		{"v0.6.0", "dev-0123456789ab", false},
	} {
		if got := doctor.Newer(c.latest, c.installed); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.latest, c.installed, got, c.want)
		}
	}
}

func TestJudge(t *testing.T) {
	for _, c := range []struct {
		name      string
		installed string
		latest    string
		err       error
		kind      doctor.VerdictKind
		detail    string
	}{
		{"behind", "hc 0.1.22", "0.1.23", nil, doctor.Behind, "0.1.23 is out, this is 0.1.22"},
		{"same", "v0.5.0", "v0.5.0", nil, doctor.Current, "current"},
		{"newer", "2.1.350 (Claude Code)", "2.1.345", nil, doctor.Current, "current"},
		{"lookup failed", "0.1.22", "", errors.New("dial tcp: no route\nmore"), doctor.Unknown,
			"couldn't check for a newer release: dial tcp: no route"},
		{"installed unreadable", "garbage", "0.1.23", nil, doctor.Unknown, "couldn't check for a newer release: can't read"},
		{"latest unreadable", "0.1.22", "nightly", nil, doctor.Unknown, "couldn't check for a newer release: can't read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := doctor.Judge(c.installed, doctor.Release{Version: c.latest}, c.err)
			if v.Kind != c.kind || !strings.HasPrefix(v.Detail, c.detail) {
				t.Errorf("Judge = %v %q, want %v %q", v.Kind, v.Detail, c.kind, c.detail)
			}
		})
	}
}
