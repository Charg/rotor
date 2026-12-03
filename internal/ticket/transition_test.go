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

// allowed is the spec's transition table, written out per actor.
var allowed = []move{
	{ticket.Draft, ticket.Ready, ticket.Human},
	{ticket.Ready, ticket.InProgress, ticket.Rotor},
	{ticket.InProgress, ticket.NeedsInput, ticket.Worker},
	{ticket.NeedsInput, ticket.InProgress, ticket.Human},
	{ticket.InProgress, ticket.Grading, ticket.Worker},
	{ticket.Grading, ticket.InProgress, ticket.Rotor},
	{ticket.Grading, ticket.Review, ticket.Rotor},
	{ticket.Grading, ticket.Failed, ticket.Rotor},
	{ticket.Review, ticket.Done, ticket.Rotor},
	{ticket.Ready, ticket.Done, ticket.Worker}, // a feature's worker checks off a ticket
	{ticket.Done, ticket.Ready, ticket.Rotor},  // a feature's graders reopen a ticket for revision
	{ticket.Ready, ticket.Failed, ticket.Human},
	{ticket.Ready, ticket.Failed, ticket.Rotor},
	{ticket.InProgress, ticket.Failed, ticket.Human},
	{ticket.InProgress, ticket.Failed, ticket.Rotor},
	{ticket.NeedsInput, ticket.Failed, ticket.Human},
	{ticket.NeedsInput, ticket.Failed, ticket.Rotor},
	{ticket.Grading, ticket.Failed, ticket.Human},
	{ticket.Review, ticket.Failed, ticket.Human},
	{ticket.Review, ticket.Failed, ticket.Rotor},
	{ticket.Review, ticket.InProgress, ticket.Rotor},
	{ticket.Failed, ticket.Ready, ticket.Human},
	{ticket.Failed, ticket.Ready, ticket.Rotor},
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
			for _, actor := range []ticket.Actor{ticket.Human, ticket.Worker, ticket.Rotor} {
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

const ticketTmpl = "---\ntitle: T%d\nstatus: %s # state\nattempts: %d\nworker: \"\"\n---\n\n# Ticket\n\nBody.\n"

// writeTicket writes ticket 00001/<n> with status and attempts under root.
func writeTicket(t *testing.T, root string, n int, status ticket.Status, attempts int) string {
	t.Helper()
	return testutil.WriteFile(t, root, fmt.Sprintf(".scratch/rotor-00001/issues/%02d-t.md", n),
		fmt.Sprintf(ticketTmpl, n, status, attempts))
}

func TestTransitionEveryAllowedMove(t *testing.T) {
	for _, m := range allowed {
		t.Run(fmt.Sprintf("%s-%s-%s", m.from, m.to, m.actor), func(t *testing.T) {
			root := t.TempDir()
			path := writeTicket(t, root, 1, m.from, 2)
			id := ticket.ID{Feature: 1, Number: 1}
			tk, ev, err := ticket.Transition(root, ticket.Request{ID: id, To: m.to, Actor: m.actor, Detail: "why"})
			if err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(path)
			if !strings.Contains(string(data), "status: "+string(m.to)+" # state\n") {
				t.Errorf("file status not updated:\n%s", data)
			}
			wantAttempts := 2
			if m.from == ticket.Failed && m.to == ticket.Ready {
				wantAttempts = 0
			}
			if tk.Attempts != wantAttempts || !strings.Contains(string(data), fmt.Sprintf("attempts: %d\n", wantAttempts)) {
				t.Errorf("attempts = %d, want %d:\n%s", tk.Attempts, wantAttempts, data)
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
		{ticket.Draft, ticket.InProgress, ticket.Rotor, "ticket 00001/01: cannot move from draft to in-progress"},
		{ticket.Draft, ticket.Ready, ticket.Worker, "draft → ready is for human, not worker"},
		{ticket.Ready, ticket.InProgress, ticket.Human, "ready → in-progress is for rotor, not human"},
		{ticket.InProgress, ticket.Grading, ticket.Human, "is for worker, not human"},
		{ticket.InProgress, ticket.Failed, ticket.Worker, "is for human or rotor, not worker"},
		{ticket.Grading, ticket.Done, ticket.Rotor, "cannot move from grading to done"},
		{ticket.Done, ticket.Failed, ticket.Human, "cannot move from done to failed"},
		{ticket.Failed, ticket.InProgress, ticket.Rotor, "cannot move from failed to in-progress"},
		{ticket.Ready, ticket.Ready, ticket.Human, "cannot move from ready to ready"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s-%s-%s", tt.from, tt.to, tt.actor), func(t *testing.T) {
			root := t.TempDir()
			path := writeTicket(t, root, 1, tt.from, 1)
			before, _ := os.ReadFile(path)
			_, _, err := ticket.Transition(root, ticket.Request{ID: ticket.ID{Feature: 1, Number: 1}, To: tt.to, Actor: tt.actor})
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
	path := writeTicket(t, root, 1, ticket.InProgress, 0)
	id := ticket.ID{Feature: 1, Number: 1}

	_, _, err := ticket.Transition(root, ticket.Request{ID: id, To: ticket.NeedsInput, Actor: ticket.Worker,
		Edit: func(*ticket.Ticket) error { return errors.New("boom") }})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if evs, _ := events.Read(root); len(evs) != 0 {
		t.Fatalf("aborted transition logged %v", evs)
	}

	_, _, err = ticket.Transition(root, ticket.Request{ID: id, To: ticket.NeedsInput, Actor: ticket.Worker,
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
	writeTicket(t, root, 1, ticket.Draft, 0)
	_, _, err := ticket.Transition(root, ticket.Request{ID: ticket.ID{Feature: 1, Number: 1}, From: ticket.Failed, To: ticket.Ready, Actor: ticket.Human})
	if err == nil || err.Error() != "ticket 00001/01 is draft, not failed" {
		t.Fatalf("err = %v", err)
	}
}

func TestTransitionMissingTicket(t *testing.T) {
	_, _, err := ticket.Transition(t.TempDir(), ticket.Request{ID: ticket.ID{Feature: 1, Number: 9}, To: ticket.Ready, Actor: ticket.Human})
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
		writeTicket(t, root, i, ticket.Draft, 0)
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 1; i <= n; i++ {
		wg.Go(func() {
			_, _, err := ticket.Transition(root, ticket.Request{ID: ticket.ID{Feature: 1, Number: i}, To: ticket.Ready, Actor: ticket.Human})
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

func TestUpdate(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, 1, ticket.InProgress, 1)
	id := ticket.ID{Feature: 1, Number: 1}

	if _, _, err := ticket.Update(root, id, ticket.Ready, ticket.Rotor, "x", nil); err == nil ||
		!strings.Contains(err.Error(), "is in-progress, not ready") {
		t.Fatalf("wrong from: err = %v", err)
	}
	if _, _, err := ticket.Update(root, id, ticket.InProgress, ticket.Rotor, "x",
		func(*ticket.Ticket) error { return errors.New("boom") }); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("aborted edit: err = %v", err)
	}
	if evs, _ := events.Read(root); len(evs) != 0 {
		t.Fatalf("refused updates logged %v", evs)
	}

	tk, ev, err := ticket.Update(root, id, ticket.InProgress, ticket.Rotor, "redispatch",
		func(tk *ticket.Ticket) error { tk.SetWorker("t9"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if tk.Status != ticket.InProgress || tk.Worker != "t9" {
		t.Errorf("ticket = %s worker %q", tk.Status, tk.Worker)
	}
	got, err := ticket.Find(root, id)
	if err != nil || got.Worker != "t9" || got.Attempts != 1 {
		t.Fatalf("on disk: %+v, %v", got, err)
	}
	evs, _ := events.Read(root)
	if len(evs) != 1 || evs[0].From != "in-progress" || evs[0].To != "in-progress" || evs[0].Actor != "rotor" ||
		evs[0].Detail != "redispatch" || !evs[0].TS.Equal(ev.TS) {
		t.Errorf("events = %+v", evs)
	}
}
