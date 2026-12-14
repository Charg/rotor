package touches

import (
	"slices"
	"testing"
)

func TestOverlap(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		// Plain paths.
		{"cmd/rotor/main.go", "cmd/rotor/main.go", true},
		{"cmd/rotor/main.go", "cmd/rotor/dispatch.go", false},
		{"internal/ticket", "internal/ticket/lock.go", true}, // a directory covers its contents
		{"internal/tick", "internal/ticket/lock.go", false},
		{"./internal/ticket/", "internal/ticket/x.go", true},
		// ** against paths and globs.
		{"internal/dispatch/**", "internal/dispatch/reap.go", true},
		{"internal/dispatch/**", "internal/dispatch", true},
		{"internal/dispatch/**", "internal/tui/**", false},
		{"internal/**", "internal/tui/**", true},
		{"**", "anything/at/all.go", true},
		{"**/*_test.go", "internal/tui/**", true},
		{"**/*_test.go", "docs/*.md", false},
		{"a/**/z.go", "a/b/c/**", true},
		{"a/**/z.go", "b/**", false},
		// Star and question mark within a segment, glob against glob.
		{"cmd/rotor/*.go", "cmd/rotor/dispatch.go", true},
		{"cmd/rotor/*.go", "cmd/rotor/*_test.go", true},
		{"cmd/rotor/*.go", "cmd/rotor/*.md", false},
		{"cmd/*/main.go", "cmd/rotor/*.go", true},
		{"cmd/*/main.go", "cmd/rotor/x.go", false},
		{"a/x?z", "a/x*", true},
		{"a/x?z", "a/xz", false},
		{"a/pre*", "a/*suf", true},
		{"a/ab*", "a/ba*", false},
		{"docs/*.md", "docs/x.md/y", false}, // a glob ending in a pattern names files, not trees
		// Classes.
		{"a/[abc].go", "a/b.go", true},
		{"a/[abc].go", "a/d.go", false},
		{"a/[^abc].go", "a/d.go", true},
		{"a/[^abc].go", "a/b.go", false},
		{"a/[a-c].go", "a/[x-z].go", true}, // two classes: assumed to overlap
		// Escapes.
		{`a/\*.go`, "a/x.go", false},
		{`a/\*.go`, "a/*.go", true},
	}
	for _, tt := range tests {
		if got := Overlap(tt.a, tt.b); got != tt.want {
			t.Errorf("Overlap(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
		if got := Overlap(tt.b, tt.a); got != tt.want {
			t.Errorf("Overlap(%q, %q) = %v, want %v (swapped)", tt.b, tt.a, got, tt.want)
		}
	}
}

func TestMatch(t *testing.T) {
	tests := []struct {
		glob, file string
		want       bool
	}{
		{"internal/foo/**", "internal/foo/a/b.go", true},
		{"internal/foo/**", "internal/foobar/x.go", false},
		{"internal/foo/**", "internal/foo/x.go", true},
		{"internal/foo", "internal/foo/a/b.go", true}, // a plain name covers what lies under it
		{"internal/foo", "internal/foobar/x.go", false},
		{"**/*_test.go", "internal/tui/model_test.go", true},
		{"**/*_test.go", "internal/tui/model.go", false},
		{"cmd/rotor/*.go", "cmd/rotor/grade.go", true},
		{"cmd/rotor/*.go", "cmd/rotor/sub/grade.go", false},
		{"docs/agents/issue-tracker.md", "docs/agents/issue-tracker.md", true},
		{"docs/*.md", "docs/agents/issue-tracker.md", false},
		{"a/[bc]/z", "a/b/z", true},
		{"internal/x?", "internal/[q]/f", false}, // the file's brackets are literal
		{"**", "anything/at/all.go", true},
	}
	for _, tt := range tests {
		if got := Match(tt.glob, tt.file); got != tt.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tt.glob, tt.file, got, tt.want)
		}
	}
	got := Outside([]string{"internal/foo/**", "docs/*.md"}, []string{"internal/foo/a.go", "docs/x.md", "go.mod", "internal/foobar/x.go"})
	if want := []string{"go.mod", "internal/foobar/x.go"}; !slices.Equal(got, want) {
		t.Errorf("Outside = %v, want %v", got, want)
	}
}

func TestCovered(t *testing.T) {
	shared := []string{"internal/repoconfig/repoconfig.go", "docs/*.md", "schemas/**"}
	tests := []struct {
		entry string
		want  bool
	}{
		{"internal/repoconfig/repoconfig.go", true}, // plain path matched
		{"docs/repo-config.md", true},               // plain path matched by a shared glob
		{"schemas/repo-config.json", true},
		{"internal/repoconfig/other.go", false}, // plain path not matched
		{"docs/sub/x.md", false},
		{"docs/*.md", true}, // glob equal to a shared glob
		{"schemas/**", true},
		{"internal/repoconfig/**", false}, // glob broader than a shared path
		{"internal/repoconfig", false},    // a directory claims more than the shared file
		{"docs/*", false},                 // a different glob, even if similar
	}
	for _, tt := range tests {
		if got := Covered(tt.entry, shared); got != tt.want {
			t.Errorf("Covered(%q) = %v, want %v", tt.entry, got, tt.want)
		}
	}
	if Covered("docs/x.md", nil) {
		t.Error("no shared globs cover nothing")
	}
}

func TestValid(t *testing.T) {
	for glob, ok := range map[string]bool{
		"docs/*.md": true, "schemas/**": true, "a/[abc].go": true, "a.go": true,
		"": false, "  ": false, "a/[b.go": false, "a/[]x": false,
	} {
		if err := Valid(glob); (err == nil) != ok {
			t.Errorf("Valid(%q) = %v, want ok %v", glob, err, ok)
		}
	}
}
