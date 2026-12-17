package reconcile

import (
	"context"
	"errors"
	"fmt"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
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

// deliverParked tells each in-progress job of a goal that is no longer held, whose live recorded
// worker never got a send-back's feedback because the goal was held then (dispatch.Parked parks it
// as the job's waiting feedback, ticket.SaveFeedback), that feedback through dispatch.Tell, then
// clears it. A job whose worker is gone keeps it for its replacement's first prompt, as for any
// lost feedback. The send is marked first (ticket.MarkSending), so a restart never tells it twice;
// a mark for another terminal is a dispatch's, which settles it. While the account hold holds it
// tells nothing.
func (r *Reconciler) deliverParked(ctx context.Context, s State) error {
	if !s.Goals.On {
		return nil
	}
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
		id := ticket.JobID(f.Serial)
		slug := s.Goals.of(id)
		if f.Status != ticket.InProgress || slug == "" || f.Worker == "" || !live[f.Worker] {
			continue
		}
		if _, _, held := s.Goals.held(id); held {
			continue
		}
		if err := r.tellParked(ctx, id, slug, f.Worker); err != nil {
			errs = append(errs, fmt.Errorf("tell %s its parked feedback: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// tellParked tells worker job id's waiting feedback, if any, and clears it once told.
func (r *Reconciler) tellParked(ctx context.Context, id ticket.ID, slug, worker string) error {
	data := r.data()
	text, err := ticket.PendingFeedback(data, id)
	if err != nil || text == "" {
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
