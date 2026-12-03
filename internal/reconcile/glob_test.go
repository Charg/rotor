package reconcile

import "testing"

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
