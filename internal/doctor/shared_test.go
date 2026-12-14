package doctor_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/testutil"
)

func TestCheckSharedTouches(t *testing.T) {
	files := func(context.Context, string) ([]string, error) {
		return []string{"internal/config/config.go", "docs/config.md", "README.md"}, nil
	}
	for _, tc := range []struct {
		shared []string
		want   doctor.Level
		detail string
	}{
		{nil, doctor.Pass, "none configured"},
		{[]string{"internal/config/config.go", "docs/*.md"}, doctor.Pass, "internal/config/config.go, docs/*.md"},
		{[]string{"internal/config/confg.go", "docs/*.md", "schemas/**"}, doctor.Warn, `"internal/config/confg.go", "schemas/**"`},
	} {
		r := doctor.CheckSharedTouches(t.Context(), "/repo", tc.shared, files)
		if r.Name != "shared touches" || r.Level != tc.want || !strings.Contains(r.Detail, tc.detail) {
			t.Errorf("CheckSharedTouches(%q) = %+v, want %s containing %q", tc.shared, r, tc.want, tc.detail)
		}
		if r.Level == doctor.Warn && (strings.Contains(r.Detail, "docs/*.md") || !strings.Contains(r.Fix, "shared_touches")) {
			t.Errorf("CheckSharedTouches(%q) = %+v: names a matching glob, or no fix", tc.shared, r)
		}
	}

	failing := func(context.Context, string) ([]string, error) { return nil, errors.New("not a repo") }
	if r := doctor.CheckSharedTouches(t.Context(), "/repo", []string{"a"}, failing); r.Level != doctor.Warn || !strings.Contains(r.Detail, "not a repo") {
		t.Errorf("listing failure = %+v", r)
	}
	if r := doctor.CheckSharedTouches(t.Context(), "/repo", nil, failing); r.Level != doctor.Pass {
		t.Errorf("none configured lists no files: %+v", r)
	}
}

func TestGitFiles(t *testing.T) {
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, repo, "docs/a b.md", "x")
	if _, err := (gitx.Git{}).Run(t.Context(), repo, "add", "docs"); err != nil {
		t.Fatal(err)
	}
	got, err := doctor.GitFiles(gitx.Git{})(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "docs/a b.md") {
		t.Fatalf("GitFiles = %q, want docs/a b.md among them", got)
	}
}
