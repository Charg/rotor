package review_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
)

// TestReviewInJobRepo: a job in a project's second repo is reviewed by that repo's reviewers, in
// review worktrees of that repo under its worktree_root, and their prompts name the repo.
func TestReviewInJobRepo(t *testing.T) {
	p := newProject(t, "correctness")
	web := p.cfg
	api := config.Default(testutil.GitRepo(t))
	api.Project, api.Data = web.Project, web.Data
	api.WorktreeRoot = filepath.Join(t.TempDir(), "api-wt")
	proj := config.NewProject(api, config.Repo{Name: "api", Config: api}, config.Repo{Name: "web", Config: web})
	p.cfg = proj.Primary().Config
	spec := filepath.Join(p.data, "jobs/feat-00002/spec.md")
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, p.data, "jobs/feat-00002/spec.md", strings.Replace(string(b), "---\n", "---\nrepo: web\n", 1))

	p.step(t)
	if got := p.names(t); !slices.Equal(got, []string{"correctness"}) {
		t.Fatalf("reviewers %v, want web's one reviewer (api has rotor's five)", got)
	}
	wt := filepath.Join(web.WorktreeDir(), "proj-00002-review-correctness")
	if got := testutil.Git(t, wt, "rev-parse", "HEAD"); got != p.sha {
		t.Errorf("review worktree at %s, want %s", got, p.sha)
	}
	if out := testutil.Git(t, web.Root, "worktree", "list"); !strings.Contains(out, "proj-00002-review-correctness") {
		t.Errorf("web's worktrees lack the review worktree:\n%s", out)
	}
	for _, c := range p.core.CallsTo("terminal.send") {
		if text := c.(hc.SendParams).Text; strings.Contains(text, "rotor reviewer") && !strings.Contains(text, "works in the repo web alone") {
			t.Errorf("reviewer prompt doesn't name web:\n%s", text)
		}
	}
}
