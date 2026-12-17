package job

import (
	"errors"
	"fmt"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// Request asks Transition to move one job.
type Request struct {
	Serial int
	// From, if set, is the status the job must be in.
	From   ticket.Status
	To     ticket.Status
	Actor  ticket.Actor
	Detail string // free text for the event log
	// Goal and Tick name the goal director's tick that asks, logged on the event; empty, the
	// process's events.SetSource applies. cmd/rotor leaves them empty and relies on SetSource; set
	// them only for an in-process caller acting for a tick other than its process's Source (one
	// process serving several ticks), where a process-wide Source would be wrong.
	Goal string
	Tick int
	// Edit, if set, runs on the freshly read job after the transition is accepted and before
	// it's written, under the same lock. An error aborts the transition and nothing is written.
	Edit func(*Job) error
}

// Transition moves a job under the main checkout root through the state machine of its kind (Check).
// Under the ticket lock it re-reads the job from disk, checks the move, applies the status (and
// failed → ready resets attempts; failed → merging needs the job to have failed at review,
// FailedFrom), runs req.Edit, writes the spec atomically and appends one event
// to the log, with the job's serial as the event's ticket. It returns the job as written and
// the logged event.
func Transition(data string, req Request) (*Job, events.Event, error) {
	unlock, err := ticket.Lock(data)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	id := FormatSerial(req.Serial)
	f, err := Find(data, req.Serial)
	if err != nil {
		return nil, events.Event{}, err
	}
	from := f.Status
	if req.From != "" && from != req.From {
		return nil, events.Event{}, fmt.Errorf("job %s is %s, not %s", id, from, req.From)
	}
	if err := Check(f.Kind, from, req.To, req.Actor); errors.Is(err, ErrNeverMoves) {
		return nil, events.Event{}, fmt.Errorf("job %s %w", id, err)
	} else if err != nil {
		return nil, events.Event{}, fmt.Errorf("job %s: %w", id, err)
	}
	if from == ticket.Failed && req.To == ticket.Merging {
		if err := failedAtReview(data, req.Serial); err != nil {
			return nil, events.Event{}, fmt.Errorf("job %s: %w", id, err)
		}
	}
	f.SetStatus(req.To)
	if from == ticket.Failed && req.To == ticket.Ready {
		f.SetAttempts(0)
	}
	if req.Edit != nil {
		if err := req.Edit(f); err != nil {
			return nil, events.Event{}, fmt.Errorf("job %s: %w", id, err)
		}
	}
	return write(data, f, from, req.To, req.Actor, req.Detail, events.Source{Goal: req.Goal, Tick: req.Tick})
}

// FailedFrom is the status job serial's last move into failed came from in evs (its raw string:
// before 00055 the PR stage was also called review), or "" when it never failed.
func FailedFrom(evs []events.Event, serial int) ticket.Status {
	id := FormatSerial(serial)
	var from ticket.Status
	for _, e := range evs {
		if e.Ticket == id && e.To == string(ticket.Failed) && e.From != string(ticket.Failed) {
			from = ticket.Status(e.From)
		}
	}
	return from
}

// Dispatched reports whether job serial has ever been dispatched in evs: any ready → in-progress
// event for it.
func Dispatched(evs []events.Event, serial int) bool {
	id := FormatSerial(serial)
	for _, e := range evs {
		if e.Ticket == id && e.From == string(ticket.Ready) && e.To == string(ticket.InProgress) {
			return true
		}
	}
	return false
}

// failedAtReview refuses failed → merging for a job that didn't fail at review: only a review
// failure can be waived.
func failedAtReview(data string, serial int) error {
	evs, err := events.Read(data)
	if err != nil {
		return err
	}
	if from := FailedFrom(evs, serial); from != ticket.Review {
		at := "with no failure in the event log"
		if from != "" {
			at = "at " + string(from)
		}
		return fmt.Errorf("it failed %s, not at review: only a job failed at review can move to merging", at)
	}
	return nil
}

// Update edits a job under root without moving it: under the ticket lock it re-reads the
// job, checks it is still in status from, runs edit, writes the spec and appends one event
// (From and To both from) to the log.
func Update(data string, serial int, from ticket.Status, actor ticket.Actor, detail string, edit func(*Job) error) (*Job, events.Event, error) {
	unlock, err := ticket.Lock(data)
	if err != nil {
		return nil, events.Event{}, err
	}
	defer unlock()

	id := FormatSerial(serial)
	f, err := Find(data, serial)
	if err != nil {
		return nil, events.Event{}, err
	}
	if f.Status != from {
		return nil, events.Event{}, fmt.Errorf("job %s is %s, not %s", id, f.Status, from)
	}
	if edit != nil {
		if err := edit(f); err != nil {
			return nil, events.Event{}, fmt.Errorf("job %s: %w", id, err)
		}
	}
	return write(data, f, from, from, actor, detail, events.Source{})
}

func write(data string, f *Job, from, to ticket.Status, actor ticket.Actor, detail string, src events.Source) (*Job, events.Event, error) {
	if err := WriteFile(f); err != nil {
		return nil, events.Event{}, err
	}
	ev := events.Event{
		TS: time.Now().UTC(), Ticket: f.ID(), From: string(from), To: string(to),
		Actor: string(actor), Detail: detail, Goal: src.Goal, Tick: src.Tick,
	}
	if err := events.Append(data, ev); err != nil {
		return f, ev, fmt.Errorf("job %s written but event not logged: %w", f.ID(), err)
	}
	return f, ev, nil
}
