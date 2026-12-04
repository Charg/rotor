package action

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
)

func TestReport(t *testing.T) {
	project := func(t *testing.T, fm string, report bool) string {
		t.Helper()
		root := t.TempDir()
		testutil.WriteFile(t, root, ".scratch/why-00009/spec.md", "---\n"+fm+"---\n# Why\n")
		if report {
			testutil.WriteFile(t, root, ".scratch/why-00009/report.md", "# Why\n\nBecause.\n")
		}
		return root
	}

	root := project(t, "status: done\nkind: spike\n", true)
	path, err := Report(root, 9)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, ".scratch/why-00009/report.md"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}

	for _, tc := range []struct {
		name, fm string
		report   bool
		want     string
	}{
		{"unfinished spike", "status: in-progress\nkind: spike\n", true, "is in-progress, not done"},
		{"done feature", "status: done\nkind: feature\n", true, "delivers none"},
		{"done spike without report.md", "status: done\nkind: spike\n", false, "report.md is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Report(project(t, tc.fm, tc.report), 9)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}

	if _, err := Report(t.TempDir(), 9); err == nil || !strings.Contains(err.Error(), "no feature 00009") {
		t.Errorf("missing feature: err = %v", err)
	}
}
