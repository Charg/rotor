package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
)

// proposalProject is a repo whose done spikes 00001 and 00002 keep open proposals (00002's P2
// closed), and draft feature 00003.
func proposalProject(t *testing.T) (repo, data string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	data = dataDir(t, repo)
	spike := "---\nstatus: done\nkind: spike\n---\n# Why\n\n## Questions\n\n1. Why?\n"
	testutil.WriteFile(t, data, "jobs/why-00001/spec.md", spike)
	testutil.WriteFile(t, data, "jobs/why-00001/proposals/P1-first.md", "---\ntitle: First\ntouches: [\"a/**\"]\nstatus: open\n---\n")
	testutil.WriteFile(t, data, "jobs/how-00002/spec.md", spike)
	testutil.WriteFile(t, data, "jobs/how-00002/proposals/P1-second.md", "---\nkind: bug\ntitle: Second\nstatus: open\n---\n")
	testutil.WriteFile(t, data, "jobs/how-00002/proposals/P2-third.md",
		"---\ntitle: Third\nafter: [P1]\nstatus: closed\noutcome: \"won't do: no\"\n---\n")
	testutil.WriteFile(t, data, "jobs/feat-00003/spec.md", "---\nstatus: draft\n---\n# Feat\n")
	return repo, data
}

func TestProposalLs(t *testing.T) {
	repo, _ := proposalProject(t)
	out, _, err := run(t, "-C", repo, "proposal", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []proposalJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "00001/P1" || got[0].Kind != "feature" || got[0].Touches[0] != "a/**" ||
		got[1].ID != "00002/P1" || got[1].Kind != "bug" || got[1].Status != "open" {
		t.Errorf("ls --json = %+v", got)
	}

	out, _, err = run(t, "-C", repo, "proposal", "ls", "00002", "--all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "OUTCOME") || !strings.Contains(out, "00002/P2  closed") || !strings.Contains(out, "won't do: no") ||
		strings.Contains(out, "00001/P1") {
		t.Errorf("ls 00002 --all:\n%s", out)
	}
	if _, _, err := run(t, "-C", repo, "proposal", "ls", "00003"); err == nil || !strings.Contains(err.Error(), "only a spike has proposals") {
		t.Errorf("ls of a feature: %v", err)
	}
}

func TestProposalCloseReopen(t *testing.T) {
	repo, data := proposalProject(t)
	t.Setenv(role.Env, "mgmt")
	if _, _, err := run(t, "-C", repo, "proposal", "close", "00001/P1", "won't do: no"); err == nil ||
		!strings.Contains(err.Error(), "only a person or the planner may triage proposals") {
		t.Errorf("close by mgmt: %v", err)
	}
	t.Setenv(role.Env, "shaper")
	if _, _, err := run(t, "-C", repo, "proposal", "close", "00001/P1", "split", "--jobs", "00003,00009"); err == nil ||
		!strings.Contains(err.Error(), "00009") {
		t.Errorf("close with a missing job: %v", err)
	}
	out, _, err := run(t, "-C", repo, "proposal", "close", "00001/P1", "folded into 00003", "--jobs", "00003")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "00001/P1: open → closed: folded into 00003" {
		t.Errorf("out = %q", out)
	}
	if f, err := job.Find(data, 3); err != nil || f.Origin != "00001/P1" {
		t.Errorf("job 00003 origin = %v, %v", f, err)
	}
	if _, _, err := run(t, "-C", repo, "proposal", "reopen", "00002/P1"); err == nil || !strings.Contains(err.Error(), "is open, not closed") {
		t.Errorf("reopen an open proposal: %v", err)
	}
	t.Setenv(role.Env, "")
	if out, _, err = run(t, "-C", repo, "proposal", "reopen", "00001/P1"); err != nil || strings.TrimSpace(out) != "00001/P1: closed → open" {
		t.Errorf("reopen = %q, %v", out, err)
	}
	t.Setenv(envJob, "00003")
	if _, _, err := run(t, "-C", repo, "proposal", "draft", "00001/P1"); err == nil || !strings.Contains(err.Error(), "$ROTOR_JOB is set") {
		t.Errorf("draft by a worker: %v", err)
	}
}

func TestProposalDraft(t *testing.T) {
	repo, data := proposalProject(t)
	out, _, err := run(t, "-C", repo, "proposal", "draft", "00002/P1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "00002/P1 drafted as 00004: ") {
		t.Errorf("out = %q", out)
	}
	f, err := job.Find(data, 4)
	if err != nil {
		t.Fatal(err)
	}
	if f.Slug != "second" || f.Origin != "00002/P1" || f.Playbook().Kind != job.KindBug {
		t.Errorf("drafted = %+v", f)
	}
	out, _, err = run(t, "-C", repo, "proposal", "ls", "00002", "--all")
	if err != nil || !strings.Contains(out, "drafted as 00004") {
		t.Errorf("ls after draft = %q, %v", out, err)
	}
}
