package main

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

type refsOpener struct{ urls []string }

func (o *refsOpener) Open(_ context.Context, url string) error {
	o.urls = append(o.urls, url)
	return nil
}

// TestJobRefs: rotor job refs lists a job's refs, closes first, each with its URL; says so for a
// job with none; and --open opens them.
func TestJobRefs(t *testing.T) {
	repo := jobProject(t)
	testutil.WriteFile(t, repo, config.FileName, "[tracker]\nkey = '[A-Z]+-\\d+'\nurl = \"https://linear.app/acme/issue/{key}\"\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/refs-00003/spec.md",
		"---\nstatus: draft\nrefs: [\"LIN-1\", \"https://x.example/9\"]\ncloses: [\"LIN-2\"]\n---\n# Refs\n")
	out, _, err := run(t, "-C", repo, "job", "refs", "3")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"closes LIN-2 https://linear.app/acme/issue/LIN-2",
		"refs LIN-1 https://linear.app/acme/issue/LIN-1",
		"refs https://x.example/9 https://x.example/9",
	}
	if got := fields(out); !slices.Equal(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}

	out, _, err = run(t, "-C", repo, "job", "refs", "00001")
	if err != nil || strings.TrimSpace(out) != "job 00001 has no tracker refs" {
		t.Errorf("no refs: %q, %v", out, err)
	}
	if _, _, err := run(t, "-C", repo, "job", "refs", "9"); err == nil {
		t.Error("refs of a missing job succeeded")
	}

	o := &refsOpener{}
	var buf bytes.Buffer
	a := &app{dir: repo, stdout: &buf, stderr: io.Discard, opener: o}
	cmd := newJobRefsCmd(a)
	cmd.SetArgs([]string{"3", "--open"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(o.urls, []string{"https://linear.app/acme/issue/LIN-2", "https://linear.app/acme/issue/LIN-1", "https://x.example/9"}) ||
		!strings.HasPrefix(buf.String(), "opened ") {
		t.Errorf("--open: opened %q, printed %q", o.urls, buf.String())
	}
}
