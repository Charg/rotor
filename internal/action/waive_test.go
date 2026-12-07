package action

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// fakeStopper records the jobs it stopped, and fails when err is set.
type fakeStopper struct {
	stopped []string
	ctxErr  error
	err     error
}

func (s *fakeStopper) Stop(ctx context.Context, f *job.Job) ([]string, error) {
	s.stopped = append(s.stopped, f.ID()+" "+string(f.Status))
	s.ctxErr = ctx.Err()
	return nil, s.err
}

// waiveProject writes job 00004 in status, with the given event log and a changes_requested
// report with one blocking finding.
func waiveProject(t *testing.T, status ticket.Status, log ...events.Event) string {
	t.Helper()
	root := t.TempDir()
	testutil.WriteFile(t, root, ".scratch/four-00004/spec.md", "---\nstatus: "+string(status)+"\n---\n# Feature four\n")
	for _, e := range log {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WriteFile(t, root, ".rotor/reports/00004.json", `{"verdict": "changes_requested", "sha": "abc", "round": 3,
"reviewers": [], "findings": [{"id": "B1", "severity": "blocking", "title": "Off by one", "evidence": "x"},
{"id": "A1", "severity": "advisory", "title": "Name"}]}`)
	return root
}

func TestWaiveJob(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status ticket.Status
		log    []events.Event
	}{
		{"in review", ticket.Review, nil},
		{"failed at review", ticket.Failed, []events.Event{{Ticket: "00004", From: "review", To: "failed", Actor: "rotor"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := waiveProject(t, tc.status, tc.log...)
			ctx, cancel := context.WithCancel(context.Background())
			cancel() // the board quit: stopping still runs, on app.Rollback
			stop := &fakeStopper{}
			res, err := WaiveJob(ctx, root, ticket.Human, 4, "  the loop is bounded  ", stop)
			if err != nil {
				t.Fatal(err)
			}
			f, err := job.Find(root, 4)
			if err != nil || f.Status != ticket.Merging {
				t.Fatalf("job = %+v, %v; want merging", f, err)
			}
			evs, _ := events.Read(root)
			last := evs[len(evs)-1]
			if last.From != string(tc.status) || last.To != "merging" || last.Actor != "human" || last.Detail != "waived: the loop is bounded" {
				t.Errorf("event = %+v", last)
			}
			rep, ok, err := review.LoadReport(root, 4)
			if err != nil || !ok || rep.Waived == nil || rep.Waived.Reason != "the loop is bounded" || rep.Verdict != review.ChangesRequested {
				t.Errorf("report = %+v, %v, %v", rep, ok, err)
			}
			if len(stop.stopped) != 1 || stop.stopped[0] != "00004 merging" || stop.ctxErr != nil {
				t.Errorf("stopped %v (ctx err %v)", stop.stopped, stop.ctxErr)
			}
			if got := res.String(); got != "00004: "+string(tc.status)+" → merging (review waived, 1 blocking finding)" {
				t.Errorf("result = %q", got)
			}
		})
	}
}

func TestWaiveJobStopFailureIsANote(t *testing.T) {
	root := waiveProject(t, ticket.Review)
	res, err := WaiveJob(context.Background(), root, ticket.Human, 4, "ok", &fakeStopper{err: errors.New("core gone")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.String(), "review not fully stopped (core gone)") {
		t.Errorf("result = %q", res)
	}
}

func TestWaiveJobRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status ticket.Status
		log    []events.Event
		actor  ticket.Actor
		reason string
		want   string
	}{
		{"failed at grading", ticket.Failed, []events.Event{{Ticket: "00004", From: "grading", To: "failed"}}, ticket.Human, "x", "only a job failed at review"},
		{"failed with no log", ticket.Failed, nil, ticket.Human, "x", "only a job failed at review"},
		{"in progress", ticket.InProgress, nil, ticket.Human, "x", "only a job in review, or failed at review"},
		{"grading", ticket.Grading, nil, ticket.Human, "x", "only a job in review"},
		{"merging", ticket.Merging, nil, ticket.Human, "x", "only a job in review"},
		{"done", ticket.Done, nil, ticket.Human, "x", "only a job in review"},
		{"no reason", ticket.Review, nil, ticket.Human, "  ", "give a reason"},
		{"a worker", ticket.Review, nil, ticket.Worker, "x", "worker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := waiveProject(t, tc.status, tc.log...)
			stop := &fakeStopper{}
			_, err := WaiveJob(context.Background(), root, tc.actor, 4, tc.reason, stop)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			f, _ := job.Find(root, 4)
			if f.Status != tc.status || len(stop.stopped) > 0 {
				t.Errorf("status %s, stopped %v", f.Status, stop.stopped)
			}
			if rep, _, _ := review.LoadReport(root, 4); rep.Waived != nil {
				t.Errorf("waiver recorded: %+v", rep.Waived)
			}
			if evs, _ := events.Read(root); len(evs) != len(tc.log) {
				t.Errorf("events = %+v", evs)
			}
		})
	}
}

func TestWaiveSpikeRefused(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, ".scratch/s-00004/spec.md", "---\nstatus: failed\nkind: spike\n---\n# S\n\n## Questions\n")
	if err := events.Append(root, events.Event{Ticket: "00004", From: "grading", To: "failed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := WaiveJob(context.Background(), root, ticket.Human, 4, "x", nil); err == nil {
		t.Fatal("spike waived")
	}
}

func TestPersonOnly(t *testing.T) {
	for env, ok := range map[string]bool{"": true, "ROTOR_ROLE": false, "ROTOR_JOB": false} {
		err := PersonOnly(func(k string) string {
			if k == env {
				return "x"
			}
			return ""
		}, "waive review")
		if ok != (err == nil) {
			t.Errorf("%s set: err = %v", env, err)
		}
		if err != nil && !strings.Contains(err.Error(), "only a person may waive review") {
			t.Errorf("err = %v", err)
		}
	}
}
