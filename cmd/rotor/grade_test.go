package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// gradingProject is project() with both tickets done and job 00001 submitted for grading,
// its worktree the linked one.
func gradingProject(t *testing.T) (repo, wt string) {
	t.Helper()
	repo, wt = project(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/02-states.md",
		"---\ntitle: State machine\nstatus: done\n---\n## Acceptance criteria\n- [ ] it works\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/spec.md",
		"---\nstatus: grading\nbranch: feature\nworktree: "+wt+"\n---\n# The feature\n")
	return repo, wt
}

func TestGradeCmd(t *testing.T) {
	repo, wt := gradingProject(t)
	core := fakeCore(t)
	// Graders boot idle; one prompted writes its ticket's verdict and finishes its turn.
	core.After("terminal.run", func(c hctest.Call) {
		terms, _ := core.List(context.Background(), hc.ListParams{Labels: c.Params.(hc.RunParams).Labels})
		_ = core.SetStatus(terms[len(terms)-1].Address, &hc.Status{State: hc.StatusIdle})
	})
	core.After("terminal.send", func(c hctest.Call) {
		addr := c.Params.(hc.SendParams).Terminal
		term, err := core.Get(context.Background(), addr)
		if err != nil {
			panic(err)
		}
		id, err := ticket.ParseID(term.Label(hc.LabelGrades))
		if err != nil {
			panic(err)
		}
		testutil.WriteFile(t, dataDir(t, repo), "state/verdicts/"+strings.ReplaceAll(id.String(), "/", "-")+".json",
			`{"verdict":"satisfied","criteria":[{"text":"it works","met":true,"evidence":"ok"}]}`)
		_ = core.SetStatus(addr, &hc.Status{State: hc.StatusWorking})
		_ = core.SetStatus(addr, &hc.Status{State: hc.StatusIdle})
	})
	old := gradePoll
	gradePoll = time.Millisecond
	t.Cleanup(func() { gradePoll = old })

	if _, _, err := run(t, "-C", wt, "grade", "00001/02"); err == nil {
		t.Fatal("grade of a ticket id")
	}
	out, _, err := run(t, "-C", wt, "grade", "--wait", "00001")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00001: grader t1 for 00001/01; grader t2 for 00001/02\n") || !strings.Contains(out, "00001: grading → review\n") {
		t.Errorf("output:\n%s", out)
	}
	f, err := job.Find(dataDir(t, repo), 1)
	if err != nil || f.Status != ticket.Review {
		t.Fatalf("feature = %+v, %v", f, err)
	}
	evs, _ := events.Read(dataDir(t, repo))
	if len(evs) != 2 || evs[0].Detail != "grade: grader t1 for 00001/01; grader t2 for 00001/02" || evs[1].Ticket != "00001" || evs[1].To != "review" {
		t.Errorf("events = %+v", evs)
	}

	if _, _, err := run(t, "-C", wt, "grade", "00001"); err == nil || !strings.Contains(err.Error(), "not grading") {
		t.Errorf("grade a review feature: %v", err)
	}
}
