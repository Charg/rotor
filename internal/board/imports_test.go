package board

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/Charg/rotor/"

// terminalImport reports whether path is internal/tui or one of the charmbracelet packages it draws
// with (Bubble Tea, lipgloss, glamour, ansi).
func terminalImport(path string) bool {
	return path == module+"internal/tui" || strings.HasPrefix(path, module+"internal/tui/") ||
		strings.HasPrefix(path, "charm.land/") || strings.HasPrefix(path, "github.com/charmbracelet/")
}

// This package is plain data for any front end: neither it nor a rotor package it imports knows a
// terminal.
func TestNoTerminalImports(t *testing.T) {
	seen := map[string]bool{}
	var walk func(pkg, via string)
	walk = func(pkg, via string) {
		if seen[pkg] {
			return
		}
		seen[pkg] = true
		via += pkg
		dir := filepath.Join("..", "..", filepath.FromSlash(pkg))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range f.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if terminalImport(path) {
					t.Errorf("%s/%s imports %s", via, e.Name(), path)
				} else if p, ok := strings.CutPrefix(path, module); ok {
					walk(p, via+" → ")
				}
			}
		}
	}
	walk("internal/board", "")
	if !seen["internal/job"] {
		t.Error("walked no import of internal/board")
	}
	// The ban catches what internal/tui itself imports.
	for _, path := range []string{"charm.land/lipgloss/v2", "charm.land/bubbletea/v2", "github.com/charmbracelet/x/ansi", module + "internal/tui"} {
		if !terminalImport(path) {
			t.Errorf("%s isn't banned", path)
		}
	}
}
