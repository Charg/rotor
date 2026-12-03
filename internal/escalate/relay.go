package escalate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Result is one escalation a Relay run delivered or dropped, or a failure. Escalations that keep
// waiting are not reported: the board shows them from the queue.
type Result struct {
	Escalation
	State  State
	Detail string
	Err    error
}

// Relay queues new escalations and hands pending ones to the mgmt terminal. The board's
// reconciler runs it once per pass; only the board holding the board lock does, so the queue has
// one writer.
type Relay struct {
	Root    string
	Project string
	Core    hc.API
	// Now is the clock for queue records (default time.Now).
	Now func() time.Time
}

func (r *Relay) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// Run does one round:
//
//  1. queue every escalation Detect finds whose key the queue has never seen;
//  2. drop pending escalations Detect no longer finds (the ticket was retried, the feature grew,
//     the concern was resolved);
//  3. send the oldest pending one to the mgmt terminal if it is ready for input, and mark it
//     delivered.
//
// One per round: mgmt goes working on it, and the status change that follows starts the next
// pass. A missing mgmt terminal, or one that is working, blocked or booting, leaves everything
// queued.
//
// A delivered record is written right after the core accepts the text. If the board dies between
// the two, the escalation is sent again on restart: at least once, never lost; normal restarts
// deliver exactly once.
func (r *Relay) Run(ctx context.Context) []Result {
	features, err := feature.Load(r.Root)
	if err != nil {
		return []Result{{Err: err}}
	}
	inbox := 0
	for _, f := range features.Features {
		if f.Kind == feature.KindInbox {
			inbox = f.Serial
		}
	}
	evs, err := events.Read(r.Root)
	if err != nil {
		return []Result{{Err: err}}
	}
	recs, err := Read(r.Root)
	if err != nil {
		return []Result{{Err: err}}
	}
	known := map[string]bool{}
	for _, rec := range recs {
		known[rec.Key] = true
	}
	current := map[string]bool{}
	for _, e := range Detect(features.Tickets, evs, inbox) {
		current[e.Key] = true
		if known[e.Key] {
			continue
		}
		rec := Record{TS: r.now(), Escalation: e, State: Queued}
		if err := Append(r.Root, rec); err != nil {
			return []Result{{Escalation: e, Err: err}}
		}
		recs = append(recs, rec)
	}

	var out []Result
	var pending []Pending
	for _, p := range PendingOf(recs) {
		if current[p.Key] {
			pending = append(pending, p)
			continue
		}
		res := Result{Escalation: p.Escalation, State: Dropped, Detail: "no longer applies"}
		res.Err = r.end(res)
		out = append(out, res)
	}
	if len(pending) == 0 {
		return out
	}

	mgmt, err := r.mgmt(ctx)
	if err != nil || mgmt == "" {
		if err != nil {
			out = append(out, Result{Escalation: pending[0].Escalation, Err: fmt.Errorf("find mgmt: %w", err)})
		}
		return out
	}
	e := pending[0].Escalation
	sent, err := hc.SendWhenReady(ctx, r.Core, hc.SendParams{Terminal: mgmt, Text: e.Line()})
	switch {
	case err != nil:
		out = append(out, Result{Escalation: e, Err: fmt.Errorf("send to mgmt %s: %w", mgmt, err)})
	case sent.Outcome == hc.SendDelivered:
		res := Result{Escalation: e, State: Delivered, Detail: "sent to mgmt " + mgmt}
		res.Err = r.end(res)
		out = append(out, res)
	}
	return out
}

// end records how an escalation ended, in the queue and in the event log.
func (r *Relay) end(res Result) error {
	err := Append(r.Root, Record{TS: r.now(), Escalation: res.Escalation, State: res.State, Detail: res.Detail})
	ev := events.Event{TS: r.now(), Actor: string(ticket.Rotor),
		Detail: fmt.Sprintf("escalation %s %s: %s", res.Event, res.State, res.Detail)}
	if res.Event == Failed || res.Event == Concern {
		ev.Ticket = res.Subject
	} else {
		ev.Detail = fmt.Sprintf("escalation %s %s %s: %s", res.Event, res.Subject, res.State, res.Detail)
	}
	return errors.Join(err, events.Append(r.Root, ev))
}

// mgmt returns the address of the project's live mgmt terminal, or "" if there is none.
func (r *Relay) mgmt(ctx context.Context) (string, error) {
	if r.Core == nil {
		return "", nil
	}
	ts, err := r.Core.List(ctx, hc.ListParams{Labels: map[string]string{
		hc.LabelProject: r.Project, hc.LabelRole: hc.RoleMgmt,
	}})
	if err != nil {
		return "", err
	}
	for _, t := range ts {
		if t.Live() {
			return t.Address, nil
		}
	}
	return "", nil
}
