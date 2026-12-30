package action

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// jobProject writes job 00004 with spec (whose frontmatter, if any, is fm) and a draft, a
// ready and a done ticket.
func jobProject(t *testing.T, fm string) string {
	t.Helper()
	root := t.TempDir()
	spec := "# Feature four\n\nBody.\n"
	if fm != "" {
		spec = "---\n" + fm + "---\n" + spec
	}
	testutil.WriteFile(t, root, "jobs/four-00004/spec.md", spec)
	testutil.WriteFile(t, root, "jobs/four-00004/issues/01-draft.md", "---\ntitle: Draft\nstatus: draft\n---\n\nBody.\n")
	testutil.WriteFile(t, root, "jobs/four-00004/issues/02-ready.md", "---\ntitle: Ready\nstatus: ready\n---\n\nBody.\n")
	testutil.WriteFile(t, root, "jobs/four-00004/issues/03-done.md", "---\ntitle: Done\nstatus: done\n---\n\nBody.\n")
	testutil.WriteFile(t, root, "jobs/four-00004/issues/04-draft.md", "---\ntitle: Draft too\nstatus: draft\n---\n\nBody.\n")
	return root
}

// TestReadyJobRepo: readying refuses a job whose repo the project lacks, naming its repos.
func TestReadyJobRepo(t *testing.T) {
	root := jobProject(t, "status: draft\nrepo: mobile\n")
	_, err := ReadyJob(root, []string{"api", "web"}, "", ticket.Human, 4)
	if err == nil || !strings.Contains(err.Error(), `repo "mobile"`) || !strings.Contains(err.Error(), "repos: api, web") {
		t.Fatalf("err = %v, want the unknown repo refused", err)
	}
	if f, _ := job.Find(root, 4); f.Status != ticket.Draft {
		t.Fatalf("job is %s, want draft", f.Status)
	}
	root = jobProject(t, "status: draft\nrepo: web\n")
	if _, err := ReadyJob(root, []string{"api", "web"}, "", ticket.Human, 4); err != nil {
		t.Fatal(err)
	}
}

// TestReadyJobMergesAfter: readying refuses a bad merges_after and readies a valid one.
func TestReadyJobMergesAfter(t *testing.T) {
	for _, tt := range []struct{ name, fm, want string }{
		{"valid", "status: draft\nmerges_after: [\"00001\"]\n", ""},
		{"itself", "status: draft\nmerges_after: [\"00004\"]\n", "merges after itself"},
		{"missing", "status: draft\nmerges_after: [\"00009\"]\n", "doesn't exist"},
		{"also blocked", "status: draft\nblocked_by: [\"00001\"]\nmerges_after: [\"00001\"]\n", "both blocked_by and merges_after"},
		{"cycle", "status: draft\nmerges_after: [\"00002\"]\n", "cycle (00004 → 00002 → 00004)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := jobProject(t, tt.fm)
			testutil.WriteFile(t, root, "jobs/one-00001/spec.md", "---\nstatus: merging\n---\n# One\n")
			testutil.WriteFile(t, root, "jobs/two-00002/spec.md", "---\nstatus: draft\nblocked_by: [\"00004\"]\n---\n# Two\n")
			_, err := ReadyJob(root, nil, "", ticket.Human, 4)
			f, _ := job.Find(root, 4)
			if tt.want == "" {
				if err != nil || f.Status != ticket.Ready {
					t.Fatalf("err = %v, job %s; want readied", err, f.Status)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if f.Status != ticket.Draft {
				t.Errorf("job is %s, want draft", f.Status)
			}
		})
	}
}

// TestReadyJobRefs: readying refuses refs or closes job.CheckRefs refuses, naming the entry and
// its field, and readies valid ones.
func TestReadyJobRefs(t *testing.T) {
	const key = `[A-Z][A-Z0-9]+-\d+`
	for _, tt := range []struct{ name, fm, key, want string }{
		{"valid", "refs: [\"LIN-1\"]\ncloses: [\"https://x.example/2\"]\n", key, ""},
		{"key without tracker", "refs: [\"LIN-1\"]\n", "", `refs entry "LIN-1"`},
		{"key not matching", "closes: [\"lin-1\"]\n", key, `closes entry "lin-1"`},
		{"non-http url", "refs: [\"ftp://x.example/1\"]\n", key, `refs entry "ftp://x.example/1"`},
		{"duplicate", "refs: [\"LIN-1\"]\ncloses: [\"LIN-1\"]\n", key, `"LIN-1" twice (in closes and refs)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := jobProject(t, "status: draft\n"+tt.fm)
			_, err := ReadyJob(root, nil, tt.key, ticket.Human, 4)
			f, _ := job.Find(root, 4)
			if tt.want == "" {
				if err != nil || f.Status != ticket.Ready {
					t.Fatalf("err = %v, job %s; want readied", err, f.Status)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if f.Status != ticket.Draft {
				t.Errorf("job is %s, want draft", f.Status)
			}
		})
	}
}

func TestReadyJob(t *testing.T) {
	for _, tt := range []struct{ name, fm string }{
		{"derived draft", ""},
		{"draft", "status: draft\n"},
		{"failed", "status: failed\nattempts: 3\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := jobProject(t, tt.fm)
			res, err := ReadyJob(root, nil, "", ticket.Human, 4)
			if err != nil {
				t.Fatal(err)
			}
			f, err := job.Find(root, 4)
			if err != nil {
				t.Fatal(err)
			}
			if f.Status != ticket.Ready || f.Derived || f.Attempts != 0 {
				t.Errorf("job %s derived=%v attempts=%d, want ready", f.Status, f.Derived, f.Attempts)
			}
			want := map[int]ticket.Status{1: ticket.Ready, 2: ticket.Ready, 3: ticket.Done, 4: ticket.Ready}
			for _, tk := range f.Tickets {
				if tk.Status != want[tk.ID.Number] {
					t.Errorf("ticket %s is %s, want %s", tk.ID, tk.Status, want[tk.ID.Number])
				}
			}
			if got := res.String(); got != "00004: "+res.Event.From+" → ready (2 draft tickets readied)" {
				t.Errorf("result = %q", got)
			}
			if len(res.Tickets) != 2 || res.Tickets[0].Number != 1 || res.Tickets[1].Number != 4 {
				t.Errorf("readied %v", res.Tickets)
			}
			var log []string
			for _, e := range readEvents(t, root) {
				log = append(log, e.Ticket+" "+e.From+"→"+e.To+" "+e.Actor)
			}
			wantLog := []string{"00004/01 draft→ready human", "00004/04 draft→ready human", "00004 " + res.Event.From + "→ready human"}
			if strings.Join(log, "\n") != strings.Join(wantLog, "\n") {
				t.Errorf("events:\n%s\nwant:\n%s", strings.Join(log, "\n"), strings.Join(wantLog, "\n"))
			}
		})
	}
}

func TestReadyJobRejects(t *testing.T) {
	tests := []struct {
		name, fm string
		actor    ticket.Actor
		want     string
	}{
		{"inbox", "status: draft\nkind: inbox\n", ticket.Human, "job 00004 is the concern inbox: it is never readied"},
		{"in progress", "status: in-progress\n", ticket.Human, "job 00004 is in-progress: only a draft or failed job can be readied"},
		{"already ready", "status: ready\n", ticket.Human, "job 00004 is ready: only a draft or failed job can be readied"},
		{"done", "status: done\n", ticket.Human, "job 00004 is done: only a draft or failed job can be readied"},
		{"worker", "status: draft\n", ticket.Worker, "draft → ready is for human or director, not worker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := jobProject(t, tt.fm)
			_, err := ReadyJob(root, nil, "", tt.actor, 4)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			f, err := job.Find(root, 4)
			if err != nil {
				t.Fatal(err)
			}
			for _, tk := range f.Tickets {
				if tk.ID.Number == 1 && tk.Status != ticket.Draft {
					t.Errorf("ticket %s moved to %s on a rejected ready", tk.ID, tk.Status)
				}
			}
			if evs := readEvents(t, root); len(evs) != 0 {
				t.Errorf("rejected ready logged %v", evs)
			}
		})
	}
	if _, err := ReadyJob(t.TempDir(), nil, "", ticket.Human, 9); err == nil || !strings.Contains(err.Error(), "no job 00009") {
		t.Errorf("missing feature: err = %v", err)
	}
}

func TestReadyBug(t *testing.T) {
	write := func(t *testing.T, spec string) string {
		t.Helper()
		root := t.TempDir()
		testutil.WriteFile(t, root, "jobs/crash-00006/spec.md", spec)
		return root
	}
	t.Run("no reproduction", func(t *testing.T) {
		root := write(t, "---\nstatus: draft\nkind: bug\n---\n# Crash\n\n## Problem\n\nIt crashes.\n")
		_, err := ReadyJob(root, nil, "", ticket.Human, 6)
		if err == nil || !strings.Contains(err.Error(), `"## Reproduction"`) {
			t.Fatalf("err = %v, want the missing section named", err)
		}
		if evs := readEvents(t, root); len(evs) != 0 {
			t.Errorf("rejected ready logged %v", evs)
		}
	})
	t.Run("ticketless with reproduction", func(t *testing.T) {
		root := write(t, "---\nstatus: draft\nkind: bug\n---\n# Crash\n\n## Reproduction\n\n1. Run it.\n")
		res, err := ReadyJob(root, nil, "", ticket.Human, 6)
		if err != nil {
			t.Fatal(err)
		}
		if res.Event.To != "ready" || len(res.Tickets) != 0 {
			t.Errorf("result %+v", res)
		}
	})
	t.Run("ticketless feature", func(t *testing.T) {
		root := write(t, "---\nstatus: draft\n---\n# Thing\n")
		_, err := ReadyJob(root, nil, "", ticket.Human, 6)
		if err == nil || !strings.Contains(err.Error(), "job 00006 has no tickets") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestReadyTicketlessChore(t *testing.T) {
	write := func(t *testing.T, fm string) string {
		t.Helper()
		root := t.TempDir()
		testutil.WriteFile(t, root, "jobs/deps-00007/spec.md", "---\nstatus: draft\nkind: chore\n"+fm+"---\n# Bump the Go modules\n")
		return root
	}
	t.Run("without touches", func(t *testing.T) {
		root := write(t, "")
		_, err := ReadyJob(root, nil, "", ticket.Human, 7)
		if err == nil || !strings.Contains(err.Error(), "job 00007 is a chore with no tickets and no touches") ||
			!strings.Contains(err.Error(), "add touches to its spec or write a ticket") {
			t.Fatalf("err = %v", err)
		}
		if evs := readEvents(t, root); len(evs) != 0 {
			t.Errorf("rejected ready logged %v", evs)
		}
	})
	t.Run("with spec touches", func(t *testing.T) {
		root := write(t, "touches: [\"go.mod\", \"go.sum\"]\n")
		res, err := ReadyJob(root, nil, "", ticket.Human, 7)
		if err != nil {
			t.Fatal(err)
		}
		if res.Event.To != "ready" || len(res.Tickets) != 0 {
			t.Errorf("result %+v", res)
		}
	})
}

// Spec touches are for a job with no tickets; one with tickets declares them on its tickets.
func TestReadyRefusesSpecTouchesWithTickets(t *testing.T) {
	root := jobProject(t, "status: draft\ntouches: [\"a/**\"]\n")
	_, err := ReadyJob(root, nil, "", ticket.Human, 4)
	if err == nil || !strings.Contains(err.Error(), "job 00004 has tickets and touches in its spec") ||
		!strings.Contains(err.Error(), "belong on its tickets") {
		t.Fatalf("err = %v", err)
	}
	if evs := readEvents(t, root); len(evs) != 0 {
		t.Errorf("rejected ready logged %v", evs)
	}
}

func TestReadySpike(t *testing.T) {
	write := func(t *testing.T, spec string, tickets bool) string {
		t.Helper()
		root := t.TempDir()
		testutil.WriteFile(t, root, "jobs/why-00008/spec.md", spec)
		if tickets {
			testutil.WriteFile(t, root, "jobs/why-00008/issues/01-a.md", "---\nstatus: draft\n---\n# 01 - A\n")
		}
		return root
	}
	t.Run("no questions", func(t *testing.T) {
		root := write(t, "---\nstatus: draft\nkind: spike\n---\n# Why\n\n## Problem\n\nSlow.\n", false)
		_, err := ReadyJob(root, nil, "", ticket.Human, 8)
		if err == nil || !strings.Contains(err.Error(), `"## Questions"`) {
			t.Fatalf("err = %v, want the missing section named", err)
		}
		if evs := readEvents(t, root); len(evs) != 0 {
			t.Errorf("rejected ready logged %v", evs)
		}
	})
	t.Run("with tickets", func(t *testing.T) {
		root := write(t, "---\nstatus: draft\nkind: spike\n---\n# Why\n\n## Questions\n\n1. Why?\n", true)
		_, err := ReadyJob(root, nil, "", ticket.Human, 8)
		if err == nil || !strings.Contains(err.Error(), "questions, not tickets") {
			t.Fatalf("err = %v", err)
		}
		if evs := readEvents(t, root); len(evs) != 0 {
			t.Errorf("rejected ready logged %v", evs)
		}
	})
	t.Run("questions and no tickets", func(t *testing.T) {
		root := write(t, "---\nstatus: draft\nkind: spike\n---\n# Why\n\n## Questions\n\n1. Why?\n", false)
		res, err := ReadyJob(root, nil, "", ticket.Human, 8)
		if err != nil {
			t.Fatal(err)
		}
		if res.Event.To != "ready" || len(res.Tickets) != 0 {
			t.Errorf("result %+v", res)
		}
	})
}

func TestFailJob(t *testing.T) {
	root := jobProject(t, "status: in-progress\nattempts: 1\n")
	ev, err := FailJob(root, ticket.Human, 4, "stuck")
	if err != nil {
		t.Fatal(err)
	}
	if ev.Ticket != "00004" || ev.From != "in-progress" || ev.To != "failed" || ev.Detail != "stuck" || ev.Actor != "human" {
		t.Errorf("event %+v", ev)
	}
	if _, err := FailJob(root, ticket.Human, 4, ""); err == nil || !strings.Contains(err.Error(), "cannot move from failed to failed") {
		t.Errorf("failing a failed feature: %v", err)
	}
}

// TestParkJob: a ready, never-dispatched job goes back to draft with its ready tickets, and
// readying it again is an ordinary ready, not a retry.
func TestParkJob(t *testing.T) {
	root := jobProject(t, "status: draft\n")
	if _, err := ReadyJob(root, nil, "", ticket.Human, 4); err != nil {
		t.Fatal(err)
	}
	before := len(readEvents(t, root))
	res, err := ParkJob(root, ticket.Human, 4)
	if err != nil {
		t.Fatal(err)
	}
	f, err := job.Find(root, 4)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.Draft {
		t.Errorf("job is %s, want draft", f.Status)
	}
	want := map[int]ticket.Status{1: ticket.Draft, 2: ticket.Draft, 3: ticket.Done, 4: ticket.Draft}
	for _, tk := range f.Tickets {
		if tk.Status != want[tk.ID.Number] {
			t.Errorf("ticket %s is %s, want %s", tk.ID, tk.Status, want[tk.ID.Number])
		}
	}
	if got := res.String(); got != "00004: ready → draft (3 ready tickets parked)" {
		t.Errorf("result = %q", got)
	}
	var log []string
	for _, e := range readEvents(t, root)[before:] {
		log = append(log, e.Ticket+" "+e.From+"→"+e.To+" "+e.Actor+" "+e.Detail)
	}
	wantLog := []string{
		"00004/01 ready→draft human parked with job 00004", "00004/02 ready→draft human parked with job 00004",
		"00004/04 ready→draft human parked with job 00004", "00004 ready→draft human ",
	}
	if strings.Join(log, "\n") != strings.Join(wantLog, "\n") {
		t.Errorf("events:\n%s\nwant:\n%s", strings.Join(log, "\n"), strings.Join(wantLog, "\n"))
	}
	if _, err := ReadyJob(root, nil, "", ticket.Human, 4); err != nil {
		t.Fatalf("readying a parked job: %v", err)
	}
	if retries := reconcile.Retries(readEvents(t, root)); retries[ticket.JobID(4)] {
		t.Error("a parked job readied again counts as a retry")
	}
}

// TestParkJobFailed: a failed job rotor never dispatched parks like a ready one, and readying it
// again is draft → ready, not a retry, even when it had been retried before.
func TestParkJobFailed(t *testing.T) {
	root := jobProject(t, "status: draft\n")
	if _, err := ReadyJob(root, nil, "", ticket.Human, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := FailJob(root, ticket.Human, 4, "held"); err != nil {
		t.Fatal(err)
	}
	if _, err := RetryJob(root, nil, "", ticket.Human, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := FailJob(root, ticket.Human, 4, "held again"); err != nil {
		t.Fatal(err)
	}
	before := len(readEvents(t, root))
	res, err := ParkJob(root, ticket.Human, 4)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.String(); got != "00004: failed → draft (3 ready tickets parked)" {
		t.Errorf("result = %q", got)
	}
	f, err := job.Find(root, 4)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.Draft {
		t.Errorf("job is %s, want draft", f.Status)
	}
	want := map[int]ticket.Status{1: ticket.Draft, 2: ticket.Draft, 3: ticket.Done, 4: ticket.Draft}
	for _, tk := range f.Tickets {
		if tk.Status != want[tk.ID.Number] {
			t.Errorf("ticket %s is %s, want %s", tk.ID, tk.Status, want[tk.ID.Number])
		}
	}
	var log []string
	for _, e := range readEvents(t, root)[before:] {
		log = append(log, e.Ticket+" "+e.From+"→"+e.To+" "+e.Actor+" "+e.Detail)
	}
	wantLog := []string{
		"00004/01 ready→draft human parked with job 00004", "00004/02 ready→draft human parked with job 00004",
		"00004/04 ready→draft human parked with job 00004", "00004 failed→draft human ",
	}
	if !slices.Equal(log, wantLog) {
		t.Errorf("events:\n%s\nwant:\n%s", strings.Join(log, "\n"), strings.Join(wantLog, "\n"))
	}
	ready, err := ReadyJob(root, nil, "", ticket.Human, 4)
	if err != nil {
		t.Fatalf("readying a parked job: %v", err)
	}
	if ready.Event.From != "draft" || ready.Event.To != "ready" {
		t.Errorf("readied %s → %s, want draft → ready", ready.Event.From, ready.Event.To)
	}
	if retries := reconcile.Retries(readEvents(t, root)); retries[ticket.JobID(4)] {
		t.Error("a parked job readied again counts as a retry")
	}
}

func TestParkJobRejects(t *testing.T) {
	for _, tt := range []struct {
		name, fm   string
		dispatched bool
		actor      ticket.Actor
		want       string
	}{
		{"draft", "status: draft\n", false, ticket.Human, "job 00004 is draft: only a ready or failed job can be parked"},
		{"in progress", "status: in-progress\n", false, ticket.Human, "job 00004 is in-progress: only a ready or failed job can be parked"},
		{"done", "status: done\n", false, ticket.Human, "job 00004 is done: only a ready or failed job can be parked"},
		{"failed, dispatched before", "status: failed\n", true, ticket.Human, "rotor job retry 00004"},
		{"failed, worker", "status: failed\n", false, ticket.Worker, "failed → draft is for human or director, not worker"},
		{"dispatched before", "status: ready\n", true, ticket.Human, "rotor job fail 00004"},
		{"worker", "status: ready\n", false, ticket.Worker, "ready → draft is for human or director, not worker"},
		{"inbox", "status: ready\nkind: inbox\n", false, ticket.Human, "is the concern inbox"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := jobProject(t, tt.fm)
			if tt.dispatched {
				for _, e := range []events.Event{
					{Ticket: "00004", From: "ready", To: "in-progress", Actor: "rotor"},
					{Ticket: "00004", From: "in-progress", To: "failed", Actor: "human"},
					{Ticket: "00004", From: "failed", To: "ready", Actor: "human"},
				} {
					if err := events.Append(root, e); err != nil {
						t.Fatal(err)
					}
				}
			}
			specPath := root + "/jobs/four-00004/spec.md"
			spec, _ := os.ReadFile(specPath)
			before := len(readEvents(t, root))
			_, err := ParkJob(root, tt.actor, 4)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if after, _ := os.ReadFile(specPath); string(after) != string(spec) {
				t.Errorf("spec changed: %q", after)
			}
			if f, _ := job.Find(root, 4); f.Tickets[1].Status != ticket.Ready {
				t.Errorf("ready ticket is %s", f.Tickets[1].Status)
			}
			if n := len(readEvents(t, root)); n != before {
				t.Errorf("%d events logged", n-before)
			}
		})
	}
}

func TestRetryJob(t *testing.T) {
	root := jobProject(t, "status: failed\nattempts: 3\n")
	res, err := RetryJob(root, nil, "", ticket.Human, 4)
	if err != nil {
		t.Fatal(err)
	}
	f, err := job.Find(root, 4)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.Ready || f.Attempts != 0 || len(res.Tickets) != 2 {
		t.Errorf("job %s attempts %d, readied %v", f.Status, f.Attempts, res.Tickets)
	}
	if _, err := RetryJob(root, nil, "", ticket.Human, 4); err == nil || err.Error() != "job 00004 is ready, not failed" {
		t.Errorf("retrying a ready feature: %v", err)
	}
	// A draft job is readied, not retried.
	root = jobProject(t, "status: draft\n")
	if _, err := RetryJob(root, nil, "", ticket.Human, 4); err == nil || err.Error() != "job 00004 is draft, not failed" {
		t.Errorf("retrying a draft feature: %v", err)
	}
}

func TestLogJob(t *testing.T) {
	evs := []events.Event{
		{Ticket: "00004", To: "ready"},
		{Ticket: "00004/01", To: "ready"},
		{Ticket: "00005", To: "ready"},
		{Ticket: "00004/02", To: "done"},
		{Ticket: "00040/01", To: "done"},
	}
	var got []string
	for _, e := range Log(evs, ticket.JobID(4)) {
		got = append(got, e.Ticket)
	}
	if want := []string{"00004", "00004/01", "00004/02"}; !slices.Equal(got, want) {
		t.Errorf("feature log %v, want %v", got, want)
	}
	if got := Log(evs, ticket.ID{Job: 4, Number: 1}); len(got) != 1 || got[0].Ticket != "00004/01" {
		t.Errorf("ticket log %v", got)
	}
}

func TestReadyRefusesConcern(t *testing.T) {
	root := jobProject(t, "status: draft\nkind: inbox\n")
	_, err := Ready(root, ticket.Human, ticket.ID{Job: 4, Number: 1})
	if err == nil || !strings.Contains(err.Error(), "ticket 00004/01 is a concern in the inbox: it is never readied") {
		t.Fatalf("err = %v", err)
	}
	tk, err := ticket.Find(root, ticket.ID{Job: 4, Number: 1})
	if err != nil || tk.Status != ticket.Draft {
		t.Fatalf("ticket %v, %v", tk, err)
	}
}

// A superseded job, like a done one, has no worker to tell.
func TestTellableSuperseded(t *testing.T) {
	for _, s := range []ticket.Status{ticket.Superseded, ticket.Done} {
		if err := Tellable(&job.Job{Serial: 4, Status: s}); err == nil || !strings.Contains(err.Error(), "no worker to tell") {
			t.Errorf("%s: err = %v", s, err)
		}
	}
	if err := Tellable(&job.Job{Serial: 4, Status: ticket.Failed}); err != nil {
		t.Errorf("failed: %v", err)
	}
}
