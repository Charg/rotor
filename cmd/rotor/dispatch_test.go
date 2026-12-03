package main

import (
	"context"
	"os"
	"strings"
	"testing"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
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

func TestDispatchAndReapCmd(t *testing.T) {
	repo, wt := project(t)
	core := fakeCore(t)

	out, _, err := run(t, "-C", wt, "dispatch", "00001/02")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00001/02: ready → in-progress, worker t1") || !strings.Contains(out, "headless:") {
		t.Errorf("dispatch output:\n%s", out)
	}
	tk, err := ticket.Find(repo, ticket.ID{Feature: 1, Number: 2})
	if err != nil {
		t.Fatal(err)
	}
	if tk.Status != ticket.InProgress || tk.Worker != "t1" {
		t.Fatalf("ticket %s worker %q", tk.Status, tk.Worker)
	}
	if len(core.Sent("t1")) != 1 {
		t.Errorf("sent %v", core.Sent("t1"))
	}

	if _, _, err := run(t, "-C", wt, "reap", "00001/02"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("reap without --force: %v", err)
	}
	out, _, err = run(t, "-C", wt, "reap", "--force", "00001/02")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed terminals t1; worktree "+tk.Worktree+"; branch "+tk.Branch) {
		t.Errorf("reap output:\n%s", out)
	}
	if _, err := os.Stat(tk.Worktree); !os.IsNotExist(err) {
		t.Errorf("worktree still there: %v", err)
	}
}
