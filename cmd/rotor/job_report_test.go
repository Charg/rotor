package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
)

// reportProject is a repo with job 00009, a done spike with a report, and job 00004, a
// done job.
func reportProject(t *testing.T) (repo, report string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/why-00009/spec.md", "---\nstatus: done\nkind: spike\n---\n# Why\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/why-00009/report.md", "# Why\n\nBecause.\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/four-00004/spec.md", "---\nstatus: done\n---\n# Four\n")
	return repo, filepath.Join(dataDir(t, repo), "jobs/why-00009/report.md")
}

func TestJobReport(t *testing.T) {
	repo, report := reportProject(t)
	out, _, err := run(t, "-C", repo, "job", "report", "00009")
	if err != nil {
		t.Fatal(err)
	}
	if out != report+"\n" {
		t.Errorf("out = %q, want %q", out, report)
	}

	out, _, err = run(t, "-C", repo, "job", "report", "00004")
	if err == nil || !strings.Contains(err.Error(), "job 00004 has no report") {
		t.Errorf("err = %v, want the action's error", err)
	}
	if out != "" {
		t.Errorf("out = %q for a feature with no report", out)
	}
}

func TestJobReportOpen(t *testing.T) {
	repo, report := reportProject(t)
	dir := t.TempDir()
	got := filepath.Join(dir, "got")
	editor := filepath.Join(dir, "editor")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf %s \"$1\" > '"+got+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", editor)
	out, _, err := run(t, "-C", repo, "job", "report", "--open", "00009")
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
