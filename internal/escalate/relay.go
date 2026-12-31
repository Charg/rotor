package escalate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ship"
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
	Data    string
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
//  1. queue every escalation Detect finds whose key the queue has never seen, except a
//     job-done of a job with frontmatter already delivered under another key since the
//     job last left done: one delivered under the old rule (keyed by the job's last
//     ticket done, when its tickets were all done) isn't repeated when the job reaches done;
//  2. drop pending escalations Detect no longer finds (the job was retried, or grew, or the
//     concern was resolved);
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
	store, err := job.Load(r.Data)
	if err != nil {
		return []Result{{Err: err}}
	}
	evs, err := events.Read(r.Data)
	if err != nil {
		return []Result{{Err: err}}
	}
	recs, err := Read(r.Data)
	if err != nil {
		return []Result{{Err: err}}
	}
	known := map[string]bool{}
	for _, rec := range recs {
		known[rec.Key] = true
	}
	found := Detect(store, evs)
	// A goal whose files can't be read gives an error result, never stops the job escalations,
	// and keeps its queued escalations (unread) rather than dropping them as no longer applying.
	gs, unread, gerrs := goalEscalations(r.Data, evs)
	found = append(found, gs...)
	// Likewise a ship record that can't be read.
	ss, shipUnread, serrs := shipEscalations(r.Data, r.now())
	found = append(found, ss...)
	// And a job's preview record.
	ps, previewUnread, perrs := previewEscalations(r.Data, r.now())
	found = append(found, ps...)
	var out []Result
	for _, err := range slices.Concat(gerrs, serrs, perrs) {
		out = append(out, Result{Err: err})
	}
	current := map[string]bool{}
	for _, e := range found {
		current[e.Key] = true
		if known[e.Key] || deliveredSince(recs, e) {
			continue
		}
		rec := Record{TS: r.now(), Escalation: e, State: Queued}
		if err := Append(r.Data, rec); err != nil {
			return []Result{{Escalation: e, Err: err}}
		}
		recs = append(recs, rec)
	}

	var pending []Pending
	for _, p := range PendingOf(recs) {
		if current[p.Key] || (isGoal(p.Event) && unread(p.Subject)) || (p.isPreview() && previewUnread(p.Job)) ||
			(isShip(p.Event) && !p.isPreview() && shipUnread(p.Repo)) {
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
	err := Append(r.Data, Record{TS: r.now(), Escalation: res.Escalation, State: res.State, Detail: res.Detail})
	ev := events.Event{TS: r.now(), Actor: string(ticket.Rotor),
		Detail: fmt.Sprintf("escalation %s %s: %s", res.Event, res.State, res.Detail)}
	if res.Event == Failed || res.Event == Concern {
		ev.Ticket = res.Subject
	} else if isGoal(res.Event) {
		ev.Ticket = goal.EventKey(res.Subject)
	} else if res.isPreview() {
		ev.Ticket = res.Job
	} else if isShip(res.Event) {
		ev.Ticket = ship.EventKey(res.Repo)
	} else {
		ev.Detail = fmt.Sprintf("escalation %s %s %s: %s", res.Event, res.Subject, res.State, res.Detail)
	}
	return errors.Join(err, events.Append(r.Data, ev))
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

// deliveredSince reports whether e is a job-done of a job with frontmatter (rekeyed) and
// one for its subject was delivered, under any key, for a transition at or after the job last
// left done before e's done. Keys carry their transition's time from the event log (see key), so
// this doesn't depend on the queue's clock.
func deliveredSince(recs []Record, e Escalation) bool {
	if e.Event != JobDone || !e.rekeyed {
		return false
	}
	for _, r := range recs {
		if r.State != Delivered || r.Event != JobDone || r.Subject != e.Subject {
			continue
		}
		if at, ok := keyTime(r.Key); ok && !at.Before(e.since) {
			return true
		}
	}
	return false
}

// keyTime is the transition time at the end of a key.
func keyTime(k string) (time.Time, bool) {
	at, err := time.Parse(time.RFC3339Nano, k[strings.LastIndexByte(k, ' ')+1:])
	return at, err == nil
}

// goalEscalations is DetectGoals over the data directory's goals. A goal whose measure history
// can't be read is left out with an error, unread reporting it (every goal when the goals can't be
// listed at all).
func goalEscalations(data string, evs []events.Event) (_ []Escalation, unread func(slug string) bool, errs []error) {
	goals, _, err := goal.List(data)
	if err != nil {
		return nil, func(string) bool { return true }, []error{fmt.Errorf("goal escalations: %w", err)}
	}
	bad := map[string]bool{}
	measures := map[string][]goal.Point{}
	var ok []*goal.Goal
	for _, g := range goals {
		ps, err := goal.Measures(data, g.Slug)
		if err != nil {
			bad[g.Slug] = true
			errs = append(errs, fmt.Errorf("goal %s escalations: %w", g.Slug, err))
			continue
		}
		measures[g.Slug] = ps
		ok = append(ok, g)
	}
	return DetectGoals(ok, evs, measures), func(slug string) bool { return bad[slug] }, errs
}
