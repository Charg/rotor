package review_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
)

var update = flag.Bool("update", false, "rewrite golden files")

func facts() review.Facts {
	return review.Facts{
		Job: "00003", Title: "Add a cache", Round: 1,
		SpecPath: "/repo/.scratch/cache-00003/spec.md",
		Tickets: []review.Ticket{
			{ID: "00003/01", Title: "Cache type", Path: "/repo/.scratch/cache-00003/issues/01-type.md"},
			{ID: "00003/02", Title: "Use it", Path: "/repo/.scratch/cache-00003/issues/02-use.md"},
		},
		Worktree: "/wt/proj-00003-review-correctness", JobWorktree: "/wt/00003",
		SHA: "1111111111111111111111111111111111111111", Base: "main", MergeBase: "2222222222222222222222222222222222222222",
		Instructions: "/wt/proj-00003-review-correctness/AGENTS.md",
	}
}

func frame(t *testing.T, r config.Reviewer, f review.Facts) review.FrameData {
	t.Helper()
	focus, err := review.Focus(r)
	if err != nil {
		t.Fatal(err)
	}
	return review.FrameData{
		Facts: f, Reviewer: r.Name, Focus: focus, Blocking: r.Blocking,
		Verdicts: []string{"/repo/.rotor/rounds/00003-01.r1.json", "/repo/.rotor/rounds/00003-02.r1.json"},
		Findings: "/repo/.rotor/findings/00003-" + r.Name + ".json",
	}
}

// TestPromptGoldens pins the review prompts; regenerate with go test ./internal/review -update.
func TestPromptGoldens(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteFile(t, dir, "docs/review/api.md", "You review the change's public API.\n\n- Exported names are documented.\n")

	round2 := facts()
	round2.Round, round2.Previous = 2, "/repo/.rotor/reviews/00003-judge.r1.json"
	retry := facts()
	retry.Problem = "invalid findings: finding 1 has no title"

	reviewers := map[string]struct {
		r config.Reviewer
		f review.Facts
	}{
		"reviewer-default":     {config.Reviewer{Name: "correctness", Default: true, Blocking: true}, facts()},
		"reviewer-checks":      {config.Reviewer{Name: "invariants", Blocking: true, Checks: []string{"Plans stay pure", "Records are written only on change"}}, facts()},
		"reviewer-prompt-file": {config.Reviewer{Name: "api", Blocking: true, Prompt: filepath.Join(dir, "docs/review/api.md")}, facts()},
		"reviewer-advisory":    {config.Reviewer{Name: "performance", Default: true, Blocking: false}, facts()},
		"reviewer-round2":      {config.Reviewer{Name: "security", Default: true, Blocking: true}, round2},
		"reviewer-retry":       {config.Reviewer{Name: "tests", Default: true, Blocking: true}, retry},
	}
	for name, tc := range reviewers {
		t.Run(name, func(t *testing.T) {
			got, err := review.RenderReviewer(frame(t, tc.r, tc.f))
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, name, got)
		})
	}

	t.Run("judge", func(t *testing.T) {
		f := round2
		f.Worktree, f.Instructions = "/wt/proj-00003-review-judge", "/wt/proj-00003-review-judge/AGENTS.md"
		got, err := review.RenderJudge(review.JudgeData{
			Facts: f,
			Reviewers: []review.JudgeReviewer{
				{Name: "correctness", Blocking: true, Findings: "/repo/.rotor/reviews/00003-correctness.r2.json"},
				{Name: "security", Blocking: true, Failed: true, Problem: "no findings written"},
				{Name: "performance", Blocking: false, Findings: "/repo/.rotor/reviews/00003-performance.r2.json"},
			},
			Report: "/repo/.rotor/findings/00003-judge.json",
		})
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, "judge", got)
	})
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/review -update)", err)
	}
	if got+"\n" != string(want) {
		t.Errorf("prompt changed (run go test ./internal/review -update if intended):\n%s\nwant:\n%s", got, want)
	}
}

func TestDefaultFocus(t *testing.T) {
	for _, d := range config.DefaultReviewers {
		if text, ok := review.DefaultFocus(d.Name); !ok || text == "" {
			t.Errorf("no embedded focus for default reviewer %s", d.Name)
		}
	}
	for _, name := range []string{"frame", "judge", "nope", "../frame", ""} {
		if _, ok := review.DefaultFocus(name); ok {
			t.Errorf("DefaultFocus(%q) found one", name)
		}
	}
	if _, err := review.Focus(config.Reviewer{Name: "nope"}); err == nil || !strings.Contains(err.Error(), "no focus") {
		t.Errorf("Focus of an unknown reviewer with no checks = %v", err)
	}
}

func TestInstructions(t *testing.T) {
	dir := t.TempDir()
	if got := review.Instructions(dir); got != "" {
		t.Errorf("Instructions = %q with none", got)
	}
	testutil.WriteFile(t, dir, "CLAUDE.md", "x")
	if got := review.Instructions(dir); got != filepath.Join(dir, "CLAUDE.md") {
		t.Errorf("Instructions = %q", got)
	}
	testutil.WriteFile(t, dir, "AGENTS.md", "x")
	if got := review.Instructions(dir); got != filepath.Join(dir, "AGENTS.md") {
		t.Errorf("Instructions = %q, want AGENTS.md first", got)
	}
}
