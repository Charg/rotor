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
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// askingProject is a repo whose job 00001 asks a question in its spec; its worker is at addr.
// Its ticket 01 is a draft.
func askingProject(t *testing.T, addr string) string {
	t.Helper()
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/spec.md",
		"---\nstatus: needs-input\nworker: "+addr+"\n---\n# The feature\n\n## Question\n\nWhich lock?\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/01-draft.md", "---\ntitle: Draft\nstatus: draft\n---\n\nBody.\n")
	return repo
}

func withCore(t *testing.T, core hc.API, a herdrapp.App) {
	t.Helper()
	oldCore, oldApp := newCore, newApp
	newCore = func(context.Context) (hc.API, error) { return core, nil }
	newApp = func() herdrapp.App { return a }
	t.Cleanup(func() { newCore, newApp = oldCore, oldApp })
}

func TestJobAnswerRelays(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   string
		wantOut string
		sent    bool
	}{
		{"idle", hc.StatusIdle, "answer relayed to worker t1", true},
		{"busy", hc.StatusWorking, "answer queued in worker t1's inbox: it is working", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := hctest.New()
			term, _ := core.Run(t.Context(), hc.RunParams{})
			_ = core.SetStatus(term.Address, &hc.Status{State: tc.state})
			withCore(t, core, apptest.New())
			repo := askingProject(t, term.Address)

			out, _, err := run(t, "-C", repo, "job", "answer", "00001", "Use flock.\nWith a timeout.")
			if err != nil {
				t.Fatal(err)
			}
			if want := "00001: needs-input → in-progress\n  " + tc.wantOut + "\n"; out != want {
				t.Errorf("out = %q, want %q", out, want)
			}
			if got := len(core.Sent(term.Address)) == 1; got != tc.sent {
				t.Errorf("sent %q", core.Sent(term.Address))
			}
			// Typed or queued in the job's inbox, the answer no longer waits.
			if waiting, _ := ticket.PendingAnswer(dataDir(t, repo), ticket.JobID(1)); waiting != "" {
				t.Errorf("waiting %q", waiting)
			}
			if queued, _ := inbox.Pending(inbox.Dir(dataDir(t, repo), 1)); (len(queued) == 1) == tc.sent {
				t.Errorf("queued %v", queued)
			}
		})
	}
}

func TestTicketLog(t *testing.T) {
	repo := askingProject(t, "t7")
	if _, _, err := run(t, "-C", repo, "ticket", "ready", "00001/01"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "ticket", "log", "00001/01")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "  draft → ready  human\n") || strings.Count(out, "\n") != 1 {
		t.Errorf("log = %q", out)
	}
	if _, _, err := run(t, "-C", repo, "ticket", "log", "00001/09"); err == nil {
		t.Error("log of an unknown ticket")
	}
}

func TestJobLogAndFocus(t *testing.T) {
	core := hctest.New()
	a := apptest.New()
	withCore(t, core, a)
	repo := askingProject(t, "t7")
	if _, _, err := run(t, "-C", repo, "job", "fail", "00001", "--reason", "stuck\nfor good"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "-C", repo, "ticket", "ready", "00001/01"); err != nil {
		t.Fatal(err)
	}
	// The job's log has its tickets' events too, each naming what it is about.
	out, _, err := run(t, "-C", repo, "job", "log", "00001")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "  00001  needs-input → failed  human: stuck …") ||
		!strings.HasSuffix(lines[1], "  00001/01  draft → ready  human") {
		t.Errorf("log = %q", out)
	}
	if _, _, err := run(t, "-C", repo, "job", "log", "00009"); err == nil {
		t.Error("log of an unknown feature")
	}

	if _, _, err := run(t, "-C", repo, "job", "focus", "00001"); err != nil {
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
	if _, _, err := run(t, "-C", repo, "job", "focus", "00001"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(attached, []string{"hc", "attach", "t7"}) {
		t.Errorf("attached %v", attached)
	}
}

func TestJobShape(t *testing.T) {
	core := hctest.New()
	withCore(t, core, nil) // no app: headless
	repo := askingProject(t, "t9")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/idea-00002/spec.md", "---\nstatus: draft\n---\n# An idea\n")
	out, _, err := run(t, "-C", repo, "job", "shape", "00002")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "started a shaping session for job 00002") || !strings.Contains(out, "hc attach ") {
		t.Errorf("out = %q", out)
	}
	runs := core.CallsTo("terminal.run")
	if len(runs) != 1 {
		t.Fatalf("%d terminals started, want 1", len(runs))
	}
	if p := runs[0].(hc.RunParams); p.Labels[hc.LabelRole] != hc.RoleShaper || p.Labels[hc.LabelJob] != "00002" || p.Cwd != repo {
		t.Errorf("run %+v", p)
	}
	if _, _, err := run(t, "-C", repo, "job", "shape", "00001"); err == nil || !strings.Contains(err.Error(), "needs-input") {
		t.Errorf("shaping a job that isn't a draft: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "job", "shape", "00002", "--proposal", "P1"); err == nil || !strings.Contains(err.Error(), "not a done spike") {
		t.Errorf("--proposal on a draft: %v", err)
	}
}

// rotor job shape on a done spike opens its triage session; --proposal names an open proposal.
func TestJobShapeTriage(t *testing.T) {
	core := hctest.New()
	withCore(t, core, nil) // no app: headless
	repo := askingProject(t, "t9")
	data := dataDir(t, repo)
	testutil.WriteFile(t, data, "jobs/why-00003/spec.md", "---\nstatus: done\nkind: spike\n---\n# Why\n\n## Questions\n\n1. Why?\n")
	testutil.WriteFile(t, data, "jobs/why-00003/proposals/P1-a.md", "---\ntitle: A\nstatus: open\n---\n")
	testutil.WriteFile(t, data, "jobs/why-00003/proposals/P2-b.md", "---\ntitle: B\nstatus: closed\noutcome: no\n---\n")
	if _, _, err := run(t, "-C", repo, "job", "shape", "00003", "--proposal", "P2"); err == nil || !strings.Contains(err.Error(), "no open proposal P2") {
		t.Errorf("--proposal naming a closed proposal: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "job", "shape", "00003", "--proposal", "x"); err == nil || !strings.Contains(err.Error(), "want P<n>") {
		t.Errorf("--proposal x: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "job", "shape", "00003", "--proposal", "P1"); err != nil {
		t.Fatal(err)
	}
	runs := core.CallsTo("terminal.run")
	if len(runs) != 1 {
		t.Fatalf("%d terminals started, want 1", len(runs))
	}
	if p := runs[0].(hc.RunParams); p.Labels[hc.LabelJob] != "00003" || p.Env["ROTOR_SHAPING_PROPOSAL"] != "P1" {
		t.Errorf("run %+v", p)
	}
	testutil.WriteFile(t, data, "jobs/why-00003/proposals/P1-a.md", "---\ntitle: A\nstatus: closed\noutcome: no\n---\n")
	if _, _, err := run(t, "-C", repo, "job", "shape", "00003"); err == nil || !strings.Contains(err.Error(), "no open proposals") {
		t.Errorf("shaping a spike with nothing to triage: %v", err)
	}
}
