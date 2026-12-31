package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// stateProject creates a repo with a draft (01), a ready (02) and a done (03) ticket and a linked
// worktree.
func stateProject(t *testing.T) (repo, wt string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	for name, status := range map[string]string{"01-draft": "draft", "02-ready": "ready", "03-done": "done"} {
		testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/"+name+".md",
			"---\ntitle: "+name+"\nstatus: "+status+"\n---\n\nBody.\n")
	}
	wt = filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	return repo, wt
}

func readTicket(t *testing.T, repo, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dataDir(t, repo), "jobs/rotor-00001/issues", name+".md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTicketTransitionCommands(t *testing.T) {
	tests := []struct {
		name     string
		worker   string // $ROTOR_JOB
		args     []string
		file     string
		wantOut  string
		wantErr  string
		wantFile []string // substrings of the ticket file afterwards
	}{
		{name: "ready", args: []string{"ready", "00001/01"}, file: "01-draft",
			wantOut: "00001/01: draft → ready", wantFile: []string{"status: ready"}},
		{name: "ready short id", args: []string{"ready", "1/1"}, file: "01-draft",
			wantOut: "00001/01: draft → ready"},

		// Rejected.
		{name: "ready from ready", args: []string{"ready", "00001/02"}, file: "02-ready",
			wantErr: "ticket 00001/02 is ready, not draft"},
		{name: "ready from done", args: []string{"ready", "00001/03"}, file: "03-done",
			wantErr: "ticket 00001/03 is done, not draft"},
		{name: "worker readies its own feature's ticket", worker: "00001", args: []string{"ready", "00001/01"}, file: "01-draft",
			wantErr: "draft → ready is for human or director, not worker"},
		{name: "bad worker env", worker: "nope", args: []string{"ready", "00001/01"}, file: "01-draft",
			wantErr: "$ROTOR_JOB: "},
		{name: "unknown ticket", args: []string{"ready", "00001/09"}, file: "01-draft",
			wantErr: "no ticket 00001/09"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, wt := stateProject(t)
			noCore(t)
			t.Setenv(envJob, tt.worker)
			before := readTicket(t, repo, tt.file)
			// Run from the worktree: writes must land in the main checkout.
			out, _, err := run(t, append([]string{"-C", wt, "ticket"}, tt.args...)...)
			after := readTicket(t, repo, tt.file)
			evs, rerr := events.Read(dataDir(t, repo))
			if rerr != nil {
				t.Fatal(rerr)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if before != after {
					t.Errorf("rejected command changed the ticket:\n%s", after)
				}
				if len(evs) != 0 {
					t.Errorf("rejected command logged %v", evs)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(out) != tt.wantOut {
				t.Errorf("out = %q, want %q", out, tt.wantOut)
			}
			for _, s := range tt.wantFile {
				if !strings.Contains(after, s) {
					t.Errorf("ticket missing %q:\n%s", s, after)
				}
			}
			if len(evs) != 1 {
				t.Fatalf("events = %v", evs)
			}
			for _, d := range []string{home.LegacyState, home.State} {
				if _, err := os.Stat(filepath.Join(wt, d)); !os.IsNotExist(err) {
					t.Errorf("%s created in the worktree: %v", d, err)
				}
			}
		})
	}
}

// caller tells a job's worker, a goal director's tick and a person apart; $ROTOR_JOB wins.
func TestCaller(t *testing.T) {
	for _, c := range []struct {
		job, role string
		want      ticket.Actor
	}{
		{"", "", ticket.Human},
		{"", "mgmt", ticket.Human},
		{"", "director", ticket.Director},
		{"00002", "", ticket.Worker},
		{"00002", "director", ticket.Worker},
	} {
		t.Setenv(envJob, c.job)
		t.Setenv(role.Env, c.role)
		if got, err := caller(); err != nil || got != c.want {
			t.Errorf("caller() with %s=%q %s=%q = %q, %v; want %q", envJob, c.job, role.Env, c.role, got, err, c.want)
		}
	}
}

// The per-ticket lifecycle's commands are gone: jobs carry it now.
func TestTicketCommands(t *testing.T) {
	root := newRootCmd(io.Discard, io.Discard)
	for parent, want := range map[string][]string{
		"ticket":   {"done", "log", "ls", "ready", "show"},
		"job":      {"answer", "ask", "fail", "focus", "log", "ls", "merge", "new", "park", "ready", "refs", "relate", "report", "retry", "shape", "show", "submit", "supersede", "tell", "waive"},
		"proposal": {"close", "draft", "ls", "reopen"},
		"goal":     {"abandon", "accept", "budget", "done", "ls", "measure", "new", "note", "pause", "reopen", "resume", "shape", "start", "status", "tick"},
	} {
		cmd, _, err := root.Find([]string{parent})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range cmd.Commands() {
			got = append(got, c.Name())
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("rotor %s commands = %v, want %v", parent, got, want)
		}
	}
}

// The commands of the per-ticket lifecycle fail rather than print help and exit 0.
func TestRemovedTicketCommandsFail(t *testing.T) {
	for _, sub := range []string{"ask", "submit", "answer", "fail", "retry", "merge", "focus"} {
		if _, _, err := run(t, "ticket", sub, "00001/01"); err == nil || !strings.Contains(err.Error(), `unknown command "`+sub+`"`) {
			t.Errorf("rotor ticket %s: err = %v", sub, err)
		}
	}
	if _, _, err := run(t, "ticket"); err != nil {
		t.Errorf("rotor ticket: %v", err)
	}
}

// noCore makes the commands see no core, so tests never reach a real one.
func noCore(t *testing.T) {
	t.Helper()
	old := newCore
	newCore = func(context.Context) (hc.API, error) { return nil, hc.ErrNoCore }
	t.Cleanup(func() { newCore = old })
}

func TestTicketEventFields(t *testing.T) {
	repo, _ := stateProject(t)
	if _, _, err := run(t, "-C", repo, "ticket", "ready", "00001/01"); err != nil {
		t.Fatal(err)
	}
	evs, err := events.Read(dataDir(t, repo))
	if err != nil {
		t.Fatal(err)
	}
	want := events.Event{Ticket: "00001/01", From: "draft", To: "ready", Actor: "human"}
	if len(evs) != 1 {
		t.Fatalf("events = %+v", evs)
	}
	if evs[0].TS.IsZero() {
		t.Error("event has no ts")
	}
	evs[0].TS = want.TS
	if evs[0] != want {
		t.Errorf("event = %+v, want %+v", evs[0], want)
	}
}
