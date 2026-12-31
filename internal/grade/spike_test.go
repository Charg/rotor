package grade_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// newSpikeProject is newJobProject with job 00002 a spike: it has questions, no tickets,
// and a report in its result file.
func newSpikeProject(t *testing.T, maxAttempts int) *fproject {
	t.Helper()
	p := newJobProject(t, maxAttempts)
	spec := p.job(t).Path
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
	testutil.WriteFile(t, p.data, "state/results/00002.md", "# Report\n\n## Can we?\n\nYes: main.go:1.\n")
	if f := p.job(t); f.Status != ticket.Grading || f.Playbook().Kind != job.KindSpike {
		t.Fatalf("spike is %s, kind %s", f.Status, f.Playbook().Kind)
	}
	return p
}

func TestSpikeGrade(t *testing.T) {
	t.Run("satisfied", func(t *testing.T) {
		p := newSpikeProject(t, 3)
		report := job.ReportPath(p.job(t))
		testutil.WriteFile(t, p.data, "jobs/feat-00002/report.md", "an earlier report\n")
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
			"spike 00002: Feature two", p.job(t).Path, "Questions", "concrete evidence",
			grade.VerdictPath(p.data, fid), job.ResultPath(p.data, fserial), proposal.Dir(p.data, fserial),
			"## Conclusion", "Every follow-up the report recommends has a proposal",
			"every proposal is grounded in the report's evidence", "Zero proposals is fine when the conclusion says why",
		} {
			if !strings.Contains(prompt[0], want) {
				t.Errorf("prompt lacks %q:\n%s", want, prompt[0])
			}
		}
		if strings.Contains(prompt[0], "rotor concern ls") {
			t.Errorf("prompt still checks concerns:\n%s", prompt[0])
		}
		p.unitAnswer(t, satisfied)
		p.step(t)
		if got := p.statuses(t); got != "done" {
			t.Errorf("statuses = %s, want done", got)
		}
		result, err := os.ReadFile(job.ResultPath(p.data, fserial))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(report)
		if err != nil || string(got) != string(result) {
			t.Errorf("report.md = %q, %v; want the result %q", got, err, result)
		}
		if _, err := os.Stat(proposal.KeptDir(p.job(t))); !os.IsNotExist(err) {
			t.Errorf("proposals/ kept with no proposals: %v", err)
		}
	})

	t.Run("satisfied with proposals", func(t *testing.T) {
		p := newSpikeProject(t, 3)
		testutil.WriteFile(t, p.data, "state/proposals/00002/P1-first.md", "---\nkind: feature\ntitle: First\n---\n\nDo it.\n")
		testutil.WriteFile(t, p.data, "state/proposals/00002/P2-second.md", "---\nkind: bug\ntitle: Second\nafter: [P1]\n---\n")
		p.step(t)
		p.unitAnswer(t, satisfied)
		p.step(t)
		if got := p.statuses(t); got != "done" {
			t.Fatalf("statuses = %s, want done", got)
		}
		ps, err := proposal.LoadKept(p.job(t))
		if err != nil {
			t.Fatal(err)
		}
		if len(ps) != 2 || ps[0].ID.String() != "00002/P1" || ps[1].After[0] != 1 {
			t.Fatalf("kept %+v", ps)
		}
		for _, pr := range ps {
			if pr.Status != proposal.Open {
				t.Errorf("%s is %q, want open", pr.ID, pr.Status)
			}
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
		if _, err := os.Stat(job.ReportPath(p.job(t))); !os.IsNotExist(err) {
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

func TestSpikeKeepsPrototypes(t *testing.T) {
	// spikeBranch commits, on the spike's branch, a prototype, a change to README.md and the
	// deletion of gone.txt, all of which main has before the branch forks.
	spikeBranch := func(t *testing.T, p *fproject) {
		t.Helper()
		testutil.WriteFile(t, p.root, "README.md", "readme\n")
		testutil.WriteFile(t, p.root, "gone.txt", "gone\n")
		testutil.Git(t, p.root, "add", "README.md", "gone.txt")
		testutil.Git(t, p.root, "commit", "-q", "-m", "base files")
		branch := p.job(t).Branch
		testutil.Git(t, p.root, "checkout", "-q", branch)
		testutil.Git(t, p.root, "merge", "-q", "main")
		testutil.WriteFile(t, p.root, "prototypes/x/a.py", "print('spike')\n")
		testutil.WriteFile(t, p.root, "README.md", "readme, as the spike left it\n")
		testutil.Git(t, p.root, "rm", "-q", "gone.txt")
		testutil.Git(t, p.root, "add", "-A", "prototypes", "README.md")
		testutil.Git(t, p.root, "commit", "-q", "-m", "spike: prototype")
		testutil.Git(t, p.root, "checkout", "-q", "main")
	}

	t.Run("satisfied", func(t *testing.T) {
		p := newSpikeProject(t, 3)
		spikeBranch(t, p)
		kept := job.PrototypesPath(p.job(t))
		testutil.WriteFile(t, kept, "stale.txt", "from an earlier round\n")
		p.step(t)
		p.unitAnswer(t, satisfied)
		p.step(t)
		if got := p.statuses(t); got != "done" {
			t.Fatalf("statuses = %s, want done", got)
		}
		if filepath.Dir(kept) != filepath.Dir(job.ReportPath(p.job(t))) {
			t.Errorf("prototypes %s are not beside the report %s", kept, job.ReportPath(p.job(t)))
		}
		for path, want := range map[string]string{
			"prototypes/x/a.py": "print('spike')\n",
			"README.md":         "readme, as the spike left it\n",
		} {
			if got, err := os.ReadFile(filepath.Join(kept, path)); err != nil || string(got) != want {
				t.Errorf("%s = %q, %v; want %q", path, got, err, want)
			}
		}
		for _, gone := range []string{"gone.txt", "stale.txt"} {
			if _, err := os.Stat(filepath.Join(kept, gone)); !os.IsNotExist(err) {
				t.Errorf("%s kept: %v", gone, err)
			}
		}
	})

	t.Run("no changes", func(t *testing.T) {
		p := newSpikeProject(t, 3)
		p.step(t)
		p.unitAnswer(t, satisfied)
		p.step(t)
		if got := p.statuses(t); got != "done" {
			t.Fatalf("statuses = %s, want done", got)
		}
		if _, err := os.Stat(job.PrototypesPath(p.job(t))); !os.IsNotExist(err) {
			t.Errorf("prototypes/ for a spike that changed nothing: %v", err)
		}
	})

	t.Run("needs revision", func(t *testing.T) {
		p := newSpikeProject(t, 3)
		spikeBranch(t, p)
		p.step(t)
		p.unitAnswer(t, revise)
		p.step(t)
		if _, err := os.Stat(job.PrototypesPath(p.job(t))); !os.IsNotExist(err) {
			t.Errorf("prototypes kept on needs_revision: %v", err)
		}
	})
}
