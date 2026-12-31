package reconcile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ticket"
)

// DeliverParked is the kind of the outcome a pass reports when telling a resumed goal's workers
// their parked feedback failed (deliverParked).
const DeliverParked Kind = "deliver-parked"

// ParkedDeliveredDetail is the event detail for telling worker the feedback a send-back parked
// while goal slug was held (dispatch.Parked).
func ParkedDeliveredDetail(slug, worker string) string {
	return "goal " + slug + " active again: parked feedback told to worker " + worker
}

// deliverParked tells each in-progress job of a goal that is not held now (goal.Holding: active
// again, confirm, done or abandoned), whose live recorded worker never got a send-back's feedback
// because the goal was held then (dispatch.Parked parks it as the job's waiting feedback,
// ticket.SaveFeedback), that feedback through dispatch.Tell, then clears it. It asks the goal
// itself rather than GoalFacts, which names only goals that share max_workers, so a goal abandoned
// while held still gets its parked feedback told. A job whose worker is gone keeps it for its
// replacement's first prompt, as for any lost feedback. The send is marked first
// (ticket.MarkSending), so a restart never tells it twice; a mark for another terminal is a
// dispatch's, which settles it. A failed send backs the job off (backoffBase) so it isn't retried
// every pass. While the account hold holds it tells nothing.
func (r *Reconciler) deliverParked(ctx context.Context, s State) error {
	data := r.data()
	if _, held, _ := limit.Held(data, r.now()); held {
		return nil
	}
	live := map[string]bool{}
	for _, term := range s.Terminals {
		if term.Live() {
			live[term.Address] = true
		}
	}
	var errs []error
	for _, f := range s.jobs() {
		if f.Status != ticket.InProgress || f.Goal == "" || f.Worker == "" || !live[f.Worker] {
			continue
		}
		id := ticket.JobID(f.Serial)
		if r.parkedBackedOff(id) {
			continue
		}
		if err := r.tellParked(ctx, id, f.Goal, f.Worker); err != nil {
			r.parkedFailed(id)
			errs = append(errs, fmt.Errorf("tell %s its parked feedback: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// parkedBackedOff reports whether a parked send to job id failed less than backoffBase ago.
func (r *Reconciler) parkedBackedOff(id ticket.ID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	until, ok := r.parkedFail[id]
	return ok && r.now().Before(until)
}

// parkedFailed backs job id's parked send off for backoffBase.
func (r *Reconciler) parkedFailed(id ticket.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.parkedFail == nil {
		r.parkedFail = map[ticket.ID]time.Time{}
	}
	r.parkedFail[id] = r.now().Add(backoffBase)
}

// tellParked tells worker job id's waiting feedback, if any and goal slug isn't held, and clears
// it once told.
func (r *Reconciler) tellParked(ctx context.Context, id ticket.ID, slug, worker string) error {
	data := r.data()
	text, err := ticket.PendingFeedback(data, id)
	if err != nil || text == "" {
		return err
	}
	if _, held, err := goal.Holding(data, slug); err != nil || held {
		return err
	}
	path := ticket.FeedbackPath(data, id)
	switch target, err := ticket.SendingTo(path); {
	case err != nil:
		return err
	case target == worker:
		// Told before a restart cut the clear short.
		return ticket.ClearFeedback(data, id)
	case target != "":
		return nil
	}
	if err := ticket.MarkSending(path, worker); err != nil {
		return err
	}
	told, err := dispatch.Tell(ctx, r.Core, data, id.Job, worker, text)
	if err != nil || !told.Delivered() {
		return errors.Join(err, ticket.UnmarkSending(path))
	}
	detail := ParkedDeliveredDetail(slug, worker)
	if told == dispatch.Queued {
		detail += " (queued in its inbox)"
	}
	return errors.Join(ticket.ClearFeedback(data, id), events.Append(data, events.Event{
		Ticket: id.String(), Actor: string(ticket.Rotor), Detail: detail,
	}))
}
