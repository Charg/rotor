package ticket_test

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

type move struct {
	from, to ticket.Status
	actor    ticket.Actor
}

// allowed is a ticket's transition table, written out per actor. Jobs have their own (see
// package job).
var allowed = []move{
	{ticket.Draft, ticket.Ready, ticket.Human},
	{ticket.Draft, ticket.Ready, ticket.Director}, // in a job the director created
	{ticket.Ready, ticket.Draft, ticket.Human},    // parked with its job
	{ticket.Ready, ticket.Draft, ticket.Director},
	{ticket.Ready, ticket.Done, ticket.Worker}, // a job's worker checks off a ticket
	{ticket.Done, ticket.Ready, ticket.Rotor},  // a job's graders reopen a ticket for revision
}

// TestCheckMatchesTable checks every (from, to, actor) combination: exactly the moves in allowed
// pass, and everything else is rejected with a TransitionError.
func TestCheckMatchesTable(t *testing.T) {
	ok := map[move]bool{}
	for _, m := range allowed {
		ok[m] = true
	}
	for _, from := range ticket.Statuses {
		for _, to := range ticket.Statuses {
			// Every status, not only TicketStatuses: the job statuses are never a ticket's.
			for _, actor := range []ticket.Actor{ticket.Human, ticket.Worker, ticket.Rotor, ticket.Director} {
				err := ticket.Check(from, to, actor)
				m := move{from, to, actor}
				var te *ticket.TransitionError
				switch {
				case ok[m] && err != nil:
					t.Errorf("%v: want allowed, got %v", m, err)
				case !ok[m] && !errors.As(err, &te):
					t.Errorf("%v: want TransitionError, got %v", m, err)
				}
			}
		}
	}
}

const ticketTmpl = "---\ntitle: T%d\nstatus: %s # state\n---\n\n# Ticket\n\nBody.\n"

// writeTicket writes ticket 00001/<n> with status under root.
func writeTicket(t *testing.T, root string, n int, status ticket.Status) string {
	t.Helper()
	return testutil.WriteFile(t, root, fmt.Sprintf("jobs/rotor-00001/issues/%02d-t.md", n),
		fmt.Sprintf(ticketTmpl, n, status))
}

func TestTransitionEveryAllowedMove(t *testing.T) {
	for _, m := range allowed {
		t.Run(fmt.Sprintf("%s-%s-%s", m.from, m.to, m.actor), func(t *testing.T) {
			root := t.TempDir()
			path := writeTicket(t, root, 1, m.from)
			id := ticket.ID{Job: 1, Number: 1}
			_, ev, err := ticket.Transition(root, ticket.Request{ID: id, To: m.to, Actor: m.actor, Detail: "why"})
			if err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(path)
			if !strings.Contains(string(data), "status: "+string(m.to)+" # state\n") {
				t.Errorf("file status not updated:\n%s", data)
			}
			evs, err := events.Read(root)
			if err != nil {
				t.Fatal(err)
			}
			want := events.Event{Ticket: "00001/01", From: string(m.from), To: string(m.to), Actor: string(m.actor), Detail: "why"}
			if len(evs) != 1 || evs[0].TS.IsZero() {
				t.Fatalf("events = %+v", evs)
			}
			if !ev.TS.Equal(evs[0].TS) {
				t.Errorf("returned event %+v differs from logged %+v", ev, evs[0])
			}
			evs[0].TS = want.TS
			if evs[0] != want {
				t.Errorf("event = %+v, want %+v", evs[0], want)
			}
		})
	}
}

func TestTransitionRejected(t *testing.T) {
	tests := []struct {
		from, to ticket.Status
		actor    ticket.Actor
		wantErr  string
	}{
		{ticket.Draft, ticket.Done, ticket.Worker, "ticket 00001/01: cannot move from draft to done"},
		{ticket.Draft, ticket.Ready, ticket.Worker, "draft → ready is for human or director, not worker"},
		{ticket.Ready, ticket.Done, ticket.Human, "ready → done is for worker, not human"},
		{ticket.Ready, ticket.InProgress, ticket.Rotor, "cannot move from ready to in-progress"},
		{ticket.Ready, ticket.Failed, ticket.Human, "cannot move from ready to failed"},
		{ticket.Ready, ticket.Ready, ticket.Human, "cannot move from ready to ready"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s-%s-%s", tt.from, tt.to, tt.actor), func(t *testing.T) {
			root := t.TempDir()
			path := writeTicket(t, root, 1, tt.from)
			before, _ := os.ReadFile(path)
			_, _, err := ticket.Transition(root, ticket.Request{ID: ticket.ID{Job: 1, Number: 1}, To: tt.to, Actor: tt.actor})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Error("rejected transition changed the file")
			}
			if evs, _ := events.Read(root); len(evs) != 0 {
				t.Errorf("rejected transition logged %v", evs)
			}
		})
	}
}

func TestTransitionEditAndAbort(t *testing.T) {
	root := t.TempDir()
	path := writeTicket(t, root, 1, ticket.Ready)
	id := ticket.ID{Job: 1, Number: 1}

	_, _, err := ticket.Transition(root, ticket.Request{ID: id, To: ticket.Done, Actor: ticket.Worker,
		Edit: func(*ticket.Ticket) error { return errors.New("boom") }})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if evs, _ := events.Read(root); len(evs) != 0 {
		t.Fatalf("aborted transition logged %v", evs)
	}

	_, _, err = ticket.Transition(root, ticket.Request{ID: id, To: ticket.Done, Actor: ticket.Worker,
		Edit: func(tk *ticket.Ticket) error { tk.AppendSection("Question", "Which way?"); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(data), "Body.\n\n## Question\n\nWhich way?\n") {
		t.Errorf("body not appended:\n%s", data)
	}
}

func TestTransitionFromMismatch(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, 1, ticket.Draft)
	_, _, err := ticket.Transition(root, ticket.Request{ID: ticket.ID{Job: 1, Number: 1}, From: ticket.Done, To: ticket.Ready, Actor: ticket.Rotor})
	if err == nil || err.Error() != "ticket 00001/01 is draft, not done" {
		t.Fatalf("err = %v", err)
	}
}

func TestTransitionMissingTicket(t *testing.T) {
	_, _, err := ticket.Transition(t.TempDir(), ticket.Request{ID: ticket.ID{Job: 1, Number: 9}, To: ticket.Ready, Actor: ticket.Human})
	if err == nil || !strings.Contains(err.Error(), "no ticket 00001/09") {
		t.Fatalf("err = %v", err)
	}
}

// TestTransitionConcurrent runs n transitions on n tickets at once. Every file must stay valid and
// the event log must hold exactly n lines.
func TestTransitionConcurrent(t *testing.T) {
	const n = 40
	root := t.TempDir()
	for i := 1; i <= n; i++ {
		writeTicket(t, root, i, ticket.Draft)
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 1; i <= n; i++ {
		wg.Go(func() {
			_, _, err := ticket.Transition(root, ticket.Request{ID: ticket.ID{Job: 1, Number: i}, To: ticket.Ready, Actor: ticket.Human})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	s, err := ticket.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Problems) != 0 || len(s.Tickets) != n {
		t.Fatalf("tickets = %d, problems = %v", len(s.Tickets), s.Problems)
	}
	for _, tk := range s.Tickets {
		if tk.Status != ticket.Ready {
			t.Errorf("%s status = %s", tk.ID, tk.Status)
		}
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != n {
		t.Fatalf("event log has %d lines, want %d", len(evs), n)
	}
	seen := map[string]bool{}
	for _, e := range evs {
		seen[e.Ticket] = true
	}
	if len(seen) != n {
		t.Errorf("events cover %d tickets, want %d", len(seen), n)
	}
}
