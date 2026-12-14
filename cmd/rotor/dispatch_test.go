package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// fakeCore swaps in a fake core whose workers start on the trust prompt and go idle once answered,
// and an app with no window.
func fakeCore(t *testing.T) *hctest.Fake {
	t.Helper()
	core := hctest.New()
	core.After("terminal.run", func(c hctest.Call) {
		_ = core.SetStatus(c.Params.(hc.RunParams).Name, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission, Msg: "trust this folder"})
	})
	core.After("terminal.keys", func(c hctest.Call) {
		_ = core.SetStatus(c.Params.(hctest.KeysCall).Terminal, &hc.Status{State: hc.StatusIdle})
	})
	oldCore, oldApp := newCore, newApp
	newCore = func(context.Context) (hc.API, error) { return core, nil }
	newApp = func() herdrapp.App {
		a := apptest.New()
		a.SetUnavailable(true)
		return a
	}
	t.Cleanup(func() { newCore, newApp = oldCore, oldApp })
	return core
}

// readyProject is project() with job 00001 ready.
func readyProject(t *testing.T) (repo, wt string) {
	t.Helper()
	repo, wt = project(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/spec.md", "---\nstatus: ready\n---\n# The feature\n")
	return repo, wt
}

func TestDispatchAndReapCmd(t *testing.T) {
	repo, wt := readyProject(t)
	core := fakeCore(t)

	if _, _, err := run(t, "-C", wt, "dispatch", "00001/02"); err == nil {
		t.Fatal("dispatch of a ticket id")
	}
	out, _, err := run(t, "-C", wt, "dispatch", "00001")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00001: ready → in-progress, worker t1") || !strings.Contains(out, "headless:") {
		t.Errorf("dispatch output:\n%s", out)
	}
	f, err := job.Find(dataDir(t, repo), 1)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.InProgress || f.Worker != "t1" {
		t.Fatalf("job %s worker %q", f.Status, f.Worker)
	}
	if len(core.Sent("t1")) != 1 {
		t.Errorf("sent %v", core.Sent("t1"))
	}

	if _, _, err := run(t, "-C", wt, "reap", "00001"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("reap without --force: %v", err)
	}
	out, _, err = run(t, "-C", wt, "reap", "--force", "00001")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed terminals t1; worktree "+f.Worktree+"; branch "+f.Branch) {
		t.Errorf("reap output:\n%s", out)
	}
	if _, err := os.Stat(f.Worktree); !os.IsNotExist(err) {
		t.Errorf("worktree still there: %v", err)
	}

	// Jobs and state live in the data directory: dispatch to reap leaves none in the main checkout.
	data := dataDir(t, repo)
	if _, err := os.Stat(filepath.Join(data, events.File)); err != nil {
		t.Errorf("no event log in the data directory: %v", err)
	}
	for _, name := range []string{home.LegacyState, home.LegacyJobs, home.State, home.Jobs} {
		if _, err := os.Stat(filepath.Join(repo, name)); !os.IsNotExist(err) {
			t.Errorf("main checkout has %s: %v", name, err)
		}
	}
}
