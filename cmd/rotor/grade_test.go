package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestGradeCmd(t *testing.T) {
	repo, wt := project(t)
	testutil.WriteFile(t, repo, ".scratch/rotor-00001/issues/03-grading.md",
		"---\ntitle: Grading\nstatus: grading\nworktree: "+wt+"\n---\n## Acceptance criteria\n- [ ] it works\n")
	core := fakeCore(t)
	// Graders boot idle; one prompted writes its verdict and finishes its turn.
	core.After("terminal.run", func(c hctest.Call) {
		terms, _ := core.List(context.Background(), hc.ListParams{Labels: c.Params.(hc.RunParams).Labels})
		_ = core.SetStatus(terms[len(terms)-1].Address, &hc.Status{State: hc.StatusIdle})
	})
	core.After("terminal.send", func(c hctest.Call) {
		addr := c.Params.(hc.SendParams).Terminal
		testutil.WriteFile(t, repo, ".rotor/verdicts/00001-03.json",
			`{"verdict":"satisfied","criteria":[{"text":"it works","met":true,"evidence":"ok"}]}`)
		_ = core.SetStatus(addr, &hc.Status{State: hc.StatusWorking})
		_ = core.SetStatus(addr, &hc.Status{State: hc.StatusIdle})
	})
	old := gradePoll
	gradePoll = time.Millisecond
	t.Cleanup(func() { gradePoll = old })

	out, _, err := run(t, "-C", wt, "grade", "--wait", "00001/03")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00001/03: grader t1\n") || !strings.Contains(out, "00001/03: grading → review\n") {
		t.Errorf("output:\n%s", out)
	}
	tk, err := ticket.Find(repo, ticket.ID{Feature: 1, Number: 3})
	if err != nil || tk.Status != ticket.Review {
		t.Fatalf("ticket = %+v, %v", tk, err)
	}
	evs, _ := events.Read(repo)
	if len(evs) != 2 || evs[0].Detail != "grade: grader t1" || evs[1].To != "review" {
		t.Errorf("events = %+v", evs)
	}

	if _, _, err := run(t, "-C", wt, "grade", "00001/03"); err == nil || !strings.Contains(err.Error(), "not grading") {
		t.Errorf("grade a review ticket: %v", err)
	}
}
