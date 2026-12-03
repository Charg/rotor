package main

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// askingProject is a repo whose ticket 03 asks a question; its worker is at addr.
func askingProject(t *testing.T, addr string) string {
	t.Helper()
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, repo, ".scratch/rotor-00001/issues/03-asking.md",
		"---\ntitle: Asking\nstatus: needs-input\nworker: "+addr+"\n---\n\nBody.\n")
	return repo
}

func withCore(t *testing.T, core hc.API, a herdrapp.App) {
	t.Helper()
	oldCore, oldApp := newCore, newApp
	newCore = func(context.Context) (hc.API, error) { return core, nil }
	newApp = func() herdrapp.App { return a }
	t.Cleanup(func() { newCore, newApp = oldCore, oldApp })
}

func TestTicketAnswerRelays(t *testing.T) {
	t.Setenv(envTicket, "")
	for _, tc := range []struct {
		name    string
		state   string
		wantOut string
		sent    bool
	}{
		{"idle", hc.StatusIdle, "answer relayed to worker t1", true},
		{"busy", hc.StatusWorking, "answer saved for the worker (worker t1 is busy); the reconciler delivers it", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := hctest.New()
			term, _ := core.Run(t.Context(), hc.RunParams{})
			_ = core.SetStatus(term.Address, &hc.Status{State: tc.state})
			withCore(t, core, apptest.New())
			repo := askingProject(t, term.Address)

			out, _, err := run(t, "-C", repo, "ticket", "answer", "00001/03", "Use flock.\nWith a timeout.")
			if err != nil {
				t.Fatal(err)
			}
			if want := "00001/03: needs-input → in-progress\n  " + tc.wantOut + "\n"; out != want {
				t.Errorf("out = %q, want %q", out, want)
			}
			if got := len(core.Sent(term.Address)) == 1; got != tc.sent {
				t.Errorf("sent %q", core.Sent(term.Address))
			}
			waiting, _ := ticket.PendingAnswer(repo, ticket.ID{Feature: 1, Number: 3})
			if (waiting == "") != tc.sent {
				t.Errorf("waiting %q", waiting)
			}
		})
	}
}

func TestTicketLogAndFocus(t *testing.T) {
	t.Setenv(envTicket, "")
	core := hctest.New()
	a := apptest.New()
	withCore(t, core, a)
	repo := askingProject(t, "t7")
	if _, _, err := run(t, "-C", repo, "ticket", "fail", "00001/03", "--reason", "stuck\nfor good"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "ticket", "log", "00001/03")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "  needs-input → failed  human: stuck …\n") || strings.Count(out, "\n") != 1 {
		t.Errorf("log = %q", out)
	}
	if _, _, err := run(t, "-C", repo, "ticket", "log", "00001/09"); err == nil {
		t.Error("log of an unknown ticket")
	}

	if _, _, err := run(t, "-C", repo, "ticket", "focus", "00001/03"); err != nil {
		t.Fatal(err)
	}
	if got := a.Focused(); !slices.Equal(got, []string{"t7"}) {
		t.Errorf("focused %v", got)
	}

	// Headless: attach here instead.
	a.SetUnavailable(true)
	var attached []string
	old := runAttach
	runAttach = func(c *exec.Cmd) error { attached = c.Args; return nil }
	t.Cleanup(func() { runAttach = old })
	if _, _, err := run(t, "-C", repo, "ticket", "focus", "00001/03"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(attached, []string{"hc", "attach", "t7"}) {
		t.Errorf("attached %v", attached)
	}
}
