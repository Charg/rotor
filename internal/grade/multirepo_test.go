package grade_test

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

// TestGradeInJobRepo: a job in a project's second repo is graded with that repo's grader command
// and verify commands, in its main checkout, and its graders' prompts name the repo.
func TestGradeInJobRepo(t *testing.T) {
	p := newJobProject(t, 3)
	web := p.cfg
	api := config.Default(testutil.GitRepo(t))
	api.Project, api.Data = web.Project, web.Data
	api.Grader.Command = []string{"api-grader"}
	api.Verify = []string{"make check"}
	proj := config.NewProject(api, config.Repo{Name: "api", Config: api}, config.Repo{Name: "web", Config: web})
	p.cfg = proj.Primary().Config
	spec := filepath.Join(p.data, "jobs/feat-00002/spec.md")
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, p.data, "jobs/feat-00002/spec.md", strings.Replace(string(b), "---\n", "---\nrepo: web\n", 1))

	p.step(t)
	runs := 0
	for _, c := range p.core.CallsTo("terminal.run") {
		rp := c.(hc.RunParams)
		if rp.Labels[hc.LabelRole] != hc.RoleGrader {
			continue
		}
		runs++
		if !slices.Equal(rp.Argv, []string{"grader-agent", "--flag"}) {
			t.Errorf("grader argv = %q, want web's grader command", rp.Argv)
		}
	}
	if runs != 3 {
		t.Fatalf("grader runs = %d, want 3 (the job's branch is found in web)", runs)
	}
	sent := 0
	for _, c := range p.core.CallsTo("terminal.send") {
		text := c.(hc.SendParams).Text
		if !strings.Contains(text, "rotor grader") {
			continue
		}
		sent++
		if !strings.Contains(text, "works in the repo web alone") || !strings.Contains(text, "just test") || strings.Contains(text, "make check") {
			t.Errorf("grader prompt doesn't grade in web:\n%s", text)
		}
	}
	if sent == 0 {
		t.Error("no grader prompt sent")
	}
}
