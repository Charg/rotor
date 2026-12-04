package grade_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// newSpikeProject is newFeatureProject with feature 00002 a spike: it has questions, no tickets,
// and a report in its result file.
func newSpikeProject(t *testing.T, maxAttempts int) *fproject {
	t.Helper()
	p := newFeatureProject(t, maxAttempts)
	spec := p.feature(t).Path
	b, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	data := strings.Replace(string(b), "---\n", "---\nkind: spike\n", 1) + "\n## Questions\n\n1. Can we?\n"
	if err := os.WriteFile(spec, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(filepath.Dir(spec), "issues")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, p.root, ".rotor/results/00002.md", "# Report\n\n## Can we?\n\nYes: main.go:1.\n")
	if f := p.feature(t); f.Status != ticket.Grading || f.Playbook().Kind != feature.KindSpike {
		t.Fatalf("spike is %s, kind %s", f.Status, f.Playbook().Kind)
	}
	return p
}

func TestSpikeGrade(t *testing.T) {
	t.Run("satisfied", func(t *testing.T) {
		p := newSpikeProject(t, 3)
		report := feature.ReportPath(p.feature(t))
		testutil.WriteFile(t, p.root, ".scratch/feat-00002/report.md", "an earlier report\n")
		p.step(t)
		gs := p.unitGraders(t)
		if len(gs) != 1 {
			t.Fatalf("graders = %+v, want one", gs)
		}
		prompt := p.core.Sent(gs[0].Address)
		if len(prompt) != 1 {
			t.Fatalf("grader got %q", prompt)
		}
		for _, want := range []string{
			"spike 00002: Feature two", p.feature(t).Path, "Questions", "concrete evidence", "rotor concern ls --all",
			grade.VerdictPath(p.root, fid), feature.ResultPath(p.root, fserial),
		} {
			if !strings.Contains(prompt[0], want) {
				t.Errorf("prompt lacks %q:\n%s", want, prompt[0])
			}
		}
		p.unitAnswer(t, satisfied)
		p.step(t)
		if got := p.statuses(t); got != "done" {
			t.Errorf("statuses = %s, want done", got)
		}
		result, err := os.ReadFile(feature.ResultPath(p.root, fserial))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(report)
		if err != nil || string(got) != string(result) {
			t.Errorf("report.md = %q, %v; want the result %q", got, err, result)
		}
	})

	t.Run("needs revision", func(t *testing.T) {
		p := newSpikeProject(t, 3)
		p.step(t)
		p.unitAnswer(t, revise)
		p.step(t)
		if got := p.statuses(t); got != "in-progress" {
			t.Fatalf("statuses = %s, want in-progress", got)
		}
		if _, err := os.Stat(feature.ReportPath(p.feature(t))); !os.IsNotExist(err) {
			t.Errorf("report written on needs_revision: %v", err)
		}
		sent := p.core.Sent(p.worker)
		if len(sent) != 1 || !strings.Contains(sent[0], "revision attempt 1/3") || !strings.Contains(sent[0], "judged the report") {
			t.Fatalf("worker got %q", sent)
		}
		if strings.Contains(sent[0], "Rotor-Ticket") {
			t.Errorf("spike feedback names a trailer: %q", sent[0])
		}
	})
}
