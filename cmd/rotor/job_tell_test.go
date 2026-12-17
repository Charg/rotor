package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// tellProject is a project whose job 00001 is in progress with worker addr.
func tellProject(t *testing.T, addr string) string {
	t.Helper()
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/spec.md",
		"---\nstatus: in-progress\nworker: "+addr+"\n---\n# The feature\n")
	return repo
}

// rotor job tell types into an idle worker, queues for a working one and saves for a gone one's
// successor, printing which and logging the message.
func TestJobTell(t *testing.T) {
	for _, tc := range []struct {
		name, state, want string
		finish            bool
	}{
		{"idle", hc.StatusIdle, "00001: typed into worker t1", false},
		{"working", hc.StatusWorking, "00001: queued in worker t1's inbox: it is working", false},
		{"gone", hc.StatusIdle, "00001: gone: worker t1 is gone; saved for the next worker", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(role.Env, "mgmt")
			core := hctest.New()
			term, _ := core.Run(t.Context(), hc.RunParams{})
			_ = core.SetStatus(term.Address, &hc.Status{State: tc.state})
			if tc.finish {
				_ = core.Finish(term.Address, 0)
			}
			withCore(t, core, apptest.New())
			repo := tellProject(t, term.Address)
			data := dataDir(t, repo)

			out, _, err := run(t, "-C", repo, "job", "tell", "00001", "Use the existing lock helper.")
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(out) != tc.want {
				t.Errorf("out = %q, want %q", out, tc.want)
			}
			msg := action.TellMessage(1, "mgmt", "Use the existing lock helper.")
			sent := core.Sent(term.Address)
			queued, _ := inbox.Pending(inbox.Dir(data, 1))
			waiting, _ := ticket.PendingFeedback(data, ticket.JobID(1))
			switch tc.name {
			case "idle":
				if len(sent) != 1 || sent[0] != msg || len(queued) != 0 || waiting != "" {
					t.Errorf("sent %q, queued %v, waiting %q", sent, queued, waiting)
				}
			case "working":
				if len(sent) != 0 || len(queued) != 1 || waiting != "" {
					t.Errorf("sent %q, queued %v, waiting %q", sent, queued, waiting)
				} else if b, _ := os.ReadFile(filepath.Join(inbox.Dir(data, 1), inbox.PendingDir, queued[0])); strings.TrimSpace(string(b)) != msg {
					t.Errorf("queued %q", b)
				}
			case "gone":
				if len(sent) != 0 || len(queued) != 0 || waiting != msg {
					t.Errorf("sent %q, queued %v, waiting %q", sent, queued, waiting)
				}
			}
			evs, _ := events.Read(data)
			if len(evs) == 0 || evs[len(evs)-1].Actor != "human" ||
				evs[len(evs)-1].Detail != "tell: "+strings.TrimPrefix(tc.want, "00001: ")+": Use the existing lock helper." {
				t.Errorf("events %+v", evs)
			}
		})
	}
}

// A job's worker or grader can't tell; a job with no worker to steer is refused.
// A goal director's tick tells a job it created: the message comes from the goal director, and
// the event is the director's, with the tick's goal and tick.
func TestJobTellDirector(t *testing.T) {
	core := hctest.New()
	term, _ := core.Run(t.Context(), hc.RunParams{})
	_ = core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle})
	withCore(t, core, apptest.New())
	repo := testutil.GitRepo(t)
	data := dataDir(t, repo)
	testutil.WriteFile(t, data, "jobs/rotor-00001/spec.md",
		"---\nstatus: in-progress\nworker: "+term.Address+"\ngoal: port\ncreated_by: tick 1\n---\n# The feature\n")
	t.Setenv(role.Env, role.Director)
	t.Setenv(role.GoalEnv, "port")
	t.Setenv(role.TickEnv, "2")
	if _, _, err := run(t, "-C", repo, "job", "tell", "00001", "Split the parser out."); err != nil {
		t.Fatal(err)
	}
	if sent := core.Sent(term.Address); len(sent) != 1 || sent[0] != action.TellMessage(1, action.TellFromDirector, "Split the parser out.") {
		t.Errorf("sent %q", sent)
	}
	evs, err := events.Read(data)
	if err != nil || len(evs) == 0 {
		t.Fatalf("events %v, %v", evs, err)
	}
	if ev := evs[len(evs)-1]; ev.Actor != string(ticket.Director) || ev.Goal != "port" || ev.Tick != 2 {
		t.Errorf("event = %+v, want the director's, goal port tick 2", ev)
	}
}

func TestJobTellRefused(t *testing.T) {
	core := hctest.New()
	term, _ := core.Run(t.Context(), hc.RunParams{})
	_ = core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle})
	withCore(t, core, apptest.New())
	repo := tellProject(t, term.Address)

	t.Setenv(envJob, "00001")
	if _, _, err := run(t, "-C", repo, "job", "tell", "00001", "hi"); err == nil || !strings.Contains(err.Error(), "only a person, mgmt") {
		t.Errorf("worker: %v", err)
	}
	t.Setenv(envJob, "")
	t.Setenv(envGrading, "00001")
	if _, _, err := run(t, "-C", repo, "job", "tell", "00001", "hi"); err == nil || !strings.Contains(err.Error(), "only a person, mgmt") {
		t.Errorf("grader: %v", err)
	}
	t.Setenv(envGrading, "")
	if len(core.Sent(term.Address)) != 0 {
		t.Errorf("sent %q", core.Sent(term.Address))
	}
	if _, _, err := run(t, "-C", repo, "job", "tell", "00001", "  "); err == nil {
		t.Error("empty message")
	}
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/spec.md", "---\nstatus: done\n---\n# The feature\n")
	if _, _, err := run(t, "-C", repo, "job", "tell", "00001", "hi"); err == nil || !strings.Contains(err.Error(), "no worker to tell") {
		t.Errorf("done job: %v", err)
	}
}
