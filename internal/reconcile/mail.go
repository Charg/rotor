package reconcile

import (
	"context"
	"errors"
	"fmt"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ticket"
)

// DeliverMail is the kind of the outcome a pass reports when pointing idle workers at their
// inbox failed (deliverMail).
const DeliverMail Kind = "deliver-mail"

// MailDetail is the event detail for pointing worker at n messages waiting in its job's inbox.
func MailDetail(worker string, n int) string {
	what := "1 waiting message"
	if n != 1 {
		what = fmt.Sprintf("%d waiting messages", n)
	}
	return "inbox: pointed idle worker " + worker + " at " + what
}

// deliverMail points each live, idle worker whose job's inbox holds messages its hooks never
// handed over (one queued as its turn ended) at them, through dispatch.TellPending: one typed line
// naming the files, which then count as delivered. A worker is a terminal labelled hc.RoleWorker
// that is its job's recorded worker. While the account hold holds it types nothing: the agent's
// next turn would be refused.
func (r *Reconciler) deliverMail(ctx context.Context, s State) error {
	data := r.data()
	if _, held, _ := limit.Held(data, r.now()); held {
		return nil
	}
	workers := map[string]int{}
	for _, f := range s.Jobs {
		if f.Worker != "" {
			workers[f.Worker] = f.Serial
		}
	}
	var errs []error
	for _, term := range s.Terminals {
		serial, ok := workers[term.Address]
		if !ok || term.Label(hc.LabelRole) != hc.RoleWorker || term.Job() != job.FormatSerial(serial) ||
			!term.Live() || term.LiveState().Phase != hc.PhaseIdle {
			continue
		}
		n, told, err := dispatch.TellPending(ctx, r.Core, data, serial, term.Address)
		if err != nil {
			errs = append(errs, fmt.Errorf("point %s at its inbox: %w", term.Address, err))
			continue
		}
		if told == dispatch.Typed {
			errs = append(errs, events.Append(data, events.Event{
				Ticket: ticket.JobID(serial).String(), Actor: string(ticket.Rotor), Detail: MailDetail(term.Address, n),
			}))
		}
	}
	return errors.Join(errs...)
}
