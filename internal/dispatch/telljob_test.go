package dispatch_test

import (
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
)

func TestTellJob(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	data := t.TempDir()
	term, err := core.Run(ctx, hc.RunParams{Argv: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	goalMD := func(status string) {
		testutil.WriteFile(t, data, "goals/port/goal.md", "---\nstatus: "+status+"\ndone_when: x\nbudget:\n  total: 10\n---\n\n# port - P\n")
	}
	f := &job.Job{Serial: 7, Worker: term.Address, Goal: "port"}

	goalMD("held")
	if told, err := dispatch.TellJob(ctx, core, data, f, "fix it"); err != nil || told != dispatch.Parked || told.Delivered() {
		t.Fatalf("held goal: %q, %v", told, err)
	}
	if sent := core.Sent(term.Address); len(sent) != 0 {
		t.Errorf("held goal's worker was told %q", sent)
	}

	goalMD("active")
	if told, err := dispatch.TellJob(ctx, core, data, f, "fix it"); err != nil || told != dispatch.Typed {
		t.Fatalf("active goal: %q, %v", told, err)
	}
	// An ad-hoc job, a job without a worker and no core.
	if told, err := dispatch.TellJob(ctx, core, data, &job.Job{Serial: 8, Worker: term.Address}, "hi"); err != nil || told != dispatch.Typed {
		t.Errorf("ad hoc: %q, %v", told, err)
	}
	if told, err := dispatch.TellJob(ctx, core, data, &job.Job{Serial: 8, Goal: "port"}, "hi"); err != nil || told != dispatch.Gone {
		t.Errorf("no worker: %q, %v", told, err)
	}
	if told, err := dispatch.TellJob(ctx, nil, data, f, "hi"); err != nil || told != dispatch.Gone {
		t.Errorf("no core: %q, %v", told, err)
	}
}
