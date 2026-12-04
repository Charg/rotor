package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
)

// unsetWorkerEnv clears the worker and grader variables for one test: workers run `just test`
// with them set.
func unsetWorkerEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{envFeature, "ROTOR_TICKET", envGrading} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
}

// reportProject is a repo with feature 00009, a done spike with a report, and feature 00004, a
// done feature.
func reportProject(t *testing.T) (repo, report string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	testutil.WriteFile(t, repo, ".scratch/why-00009/spec.md", "---\nstatus: done\nkind: spike\n---\n# Why\n")
	testutil.WriteFile(t, repo, ".scratch/why-00009/report.md", "# Why\n\nBecause.\n")
	testutil.WriteFile(t, repo, ".scratch/four-00004/spec.md", "---\nstatus: done\n---\n# Four\n")
	return repo, filepath.Join(repo, ".scratch/why-00009/report.md")
}

func TestFeatureReport(t *testing.T) {
	unsetWorkerEnv(t)
	repo, report := reportProject(t)
	out, _, err := run(t, "-C", repo, "feature", "report", "00009")
	if err != nil {
		t.Fatal(err)
	}
	if out != report+"\n" {
		t.Errorf("out = %q, want %q", out, report)
	}

	out, _, err = run(t, "-C", repo, "feature", "report", "00004")
	if err == nil || !strings.Contains(err.Error(), "feature 00004 has no report") {
		t.Errorf("err = %v, want the action's error", err)
	}
	if out != "" {
		t.Errorf("out = %q for a feature with no report", out)
	}
}

func TestFeatureReportOpen(t *testing.T) {
	unsetWorkerEnv(t)
	repo, report := reportProject(t)
	dir := t.TempDir()
	got := filepath.Join(dir, "got")
	editor := filepath.Join(dir, "editor")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf %s \"$1\" > '"+got+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", editor)
	out, _, err := run(t, "-C", repo, "feature", "report", "--open", "00009")
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Errorf("out = %q, want nothing printed with --open", out)
	}
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != report {
		t.Errorf("editor got %q, want %q", data, report)
	}
}
