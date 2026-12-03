package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
)

// stateProject creates a repo with tickets in several states and a linked worktree.
func stateProject(t *testing.T) (repo, wt string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	for name, status := range map[string]string{
		"01-draft": "draft", "02-working": "in-progress", "03-asking": "needs-input",
		"04-failed": "failed", "05-other": "in-progress",
	} {
		testutil.WriteFile(t, repo, ".scratch/rotor-00001/issues/"+name+".md",
			"---\ntitle: "+name+"\nstatus: "+status+"\nattempts: 3\n---\n\nBody.\n")
	}
	wt = filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	return repo, wt
}

func readTicket(t *testing.T, repo, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".scratch/rotor-00001/issues", name+".md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTicketTransitionCommands(t *testing.T) {
	tests := []struct {
		name     string
		worker   string // $ROTOR_TICKET
		args     []string
		result   bool // write the result file first
		file     string
		wantOut  string
		wantErr  string
		wantFile []string // substrings of the ticket file afterwards
		// wantEvents is how many events a command logs (default 1).
		wantEvents int
	}{
		{name: "ready", args: []string{"ready", "00001/01"}, file: "01-draft",
			wantOut: "00001/01: draft → ready", wantFile: []string{"status: ready"}},
		{name: "fail", args: []string{"fail", "00001/02", "--reason", "stuck"}, file: "02-working",
			wantOut: "00001/02: in-progress → failed", wantFile: []string{"status: failed"}},
		{name: "retry resets attempts", args: []string{"retry", "1/4"}, file: "04-failed",
			wantOut: "00001/04: failed → ready", wantFile: []string{"status: ready", "attempts: 0"}},
		{name: "answer", args: []string{"answer", "00001/03", "Use flock."}, file: "03-asking", wantEvents: 2,
			wantOut:  "00001/03: needs-input → in-progress\n  answer saved for the worker (the ticket has no worker); the reconciler delivers it",
			wantFile: []string{"status: in-progress", "Body.\n\n## Answer\n\nUse flock.\n"}},
		{name: "ask", worker: "00001/02", args: []string{"ask", "Which lock?"}, file: "02-working",
			wantOut: "00001/02: in-progress → needs-input", wantFile: []string{"status: needs-input", "## Question\n\nWhich lock?\n"}},
		{name: "ask with own id", worker: "00001/02", args: []string{"ask", "00001/02", "Which lock?"}, file: "02-working",
			wantOut: "00001/02: in-progress → needs-input"},
		{name: "submit", worker: "00001/02", args: []string{"submit"}, result: true, file: "02-working",
			wantOut: "00001/02: in-progress → grading", wantFile: []string{"status: grading"}},

		// Rejected.
		{name: "ready from in-progress", args: []string{"ready", "00001/02"}, file: "02-working",
			wantErr: "ticket 00001/02 is in-progress, not draft"},
		{name: "answer without question", args: []string{"answer", "00001/02", "x"}, file: "02-working",
			wantErr: "ticket 00001/02 is in-progress, not needs-input"},
		{name: "retry not failed", args: []string{"retry", "00001/01"}, file: "01-draft",
			wantErr: "ticket 00001/01 is draft, not failed"},
		{name: "ask while asking", worker: "00001/03", args: []string{"ask", "again?"}, file: "03-asking",
			wantErr: "ticket 00001/03 is needs-input, not in-progress"},
		{name: "fail draft", args: []string{"fail", "00001/01"}, file: "01-draft",
			wantErr: "cannot move from draft to failed"},
		{name: "ask needs worker", args: []string{"ask", "q?"}, file: "02-working",
			wantErr: "worker-only command: $ROTOR_TICKET is not set"},
		{name: "submit needs worker", args: []string{"submit"}, result: true, file: "02-working",
			wantErr: "worker-only command: $ROTOR_TICKET is not set"},
		{name: "submit needs result", worker: "00001/02", args: []string{"submit"}, file: "02-working",
			wantErr: "write the result to "},
		{name: "worker submit other ticket", worker: "00001/02", args: []string{"submit", "00001/05"}, result: true, file: "05-other",
			wantErr: "worker for 00001/02 may not act on ticket 00001/05"},
		{name: "worker ask other ticket", worker: "00001/02", args: []string{"ask", "00001/05", "q?"}, file: "05-other",
			wantErr: "worker for 00001/02 may not act on ticket 00001/05"},
		{name: "worker fail other ticket", worker: "00001/02", args: []string{"fail", "00001/05"}, file: "05-other",
			wantErr: "worker for 00001/02 may not act on ticket 00001/05"},
		{name: "worker fail own ticket", worker: "00001/02", args: []string{"fail", "00001/02"}, file: "02-working",
			wantErr: "in-progress → failed is for human or rotor, not worker"},
		{name: "worker answers itself", worker: "00001/03", args: []string{"answer", "00001/03", "yes"}, file: "03-asking",
			wantErr: "needs-input → in-progress is for human, not worker"},
		{name: "bad worker env", worker: "nope", args: []string{"submit"}, file: "02-working",
			wantErr: "$ROTOR_TICKET: invalid ticket id"},
		{name: "empty answer", args: []string{"answer", "00001/03", "  "}, file: "03-asking",
			wantErr: "empty answer"},
		{name: "unknown ticket", args: []string{"ready", "00001/09"}, file: "01-draft",
			wantErr: "no ticket 00001/09"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, wt := stateProject(t)
			noCore(t)
			t.Setenv(envTicket, tt.worker)
			if tt.result {
				testutil.WriteFile(t, repo, ".rotor/results/00001-02.md", "done\n")
			}
			before := readTicket(t, repo, tt.file)
			// Run from the worktree: writes must land in the main checkout.
			out, _, err := run(t, append([]string{"-C", wt, "ticket"}, tt.args...)...)
			after := readTicket(t, repo, tt.file)
			evs, rerr := events.Read(repo)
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
			if len(evs) != max(tt.wantEvents, 1) {
				t.Fatalf("events = %v", evs)
			}
			if _, err := os.Stat(filepath.Join(wt, ".rotor")); !os.IsNotExist(err) {
				t.Errorf(".rotor created in the worktree: %v", err)
			}
		})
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
	t.Setenv(envTicket, "")
	if _, _, err := run(t, "-C", repo, "ticket", "fail", "00001/02", "--reason", "stuck"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envTicket, "00001/05")
	if _, _, err := run(t, "-C", repo, "ticket", "ask", "Which lock?"); err != nil {
		t.Fatal(err)
	}
	evs, err := events.Read(repo)
	if err != nil {
		t.Fatal(err)
	}
	want := []events.Event{
		{Ticket: "00001/02", From: "in-progress", To: "failed", Actor: "human", Detail: "stuck"},
		{Ticket: "00001/05", From: "in-progress", To: "needs-input", Actor: "worker", Detail: "Which lock?"},
	}
	if len(evs) != len(want) {
		t.Fatalf("events = %+v", evs)
	}
	for i := range want {
		if evs[i].TS.IsZero() {
			t.Errorf("event %d has no ts", i)
		}
		evs[i].TS = want[i].TS
		if evs[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, evs[i], want[i])
		}
	}
}
