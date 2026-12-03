package dispatch

import (
	"context"
	"errors"
	"slices"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// clearWorkers removes t's worker terminals (any labelled with the ticket that isn't a grader, and
// the one at t.Worker) and closes their tabs, so a new worker can take the name and tab. It refuses
// while one of them is still live: only a dead worker is replaced.
func (d *Dispatcher) clearWorkers(ctx context.Context, t *ticket.Ticket) error {
	terms, err := d.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		LabelProject: d.Config.Project, LabelTicket: t.ID.String(),
	}})
	if err != nil {
		return err
	}
	if t.Worker != "" && !slices.ContainsFunc(terms, func(term hc.Terminal) bool { return term.Address == t.Worker }) {
		switch term, err := d.Core.Get(ctx, t.Worker); {
		case hc.IsKind(err, hc.KindNotFound):
		case err != nil:
			return err
		default:
			terms = append(terms, term)
		}
	}
	var errs []error
	for _, term := range terms {
		if term.Label(LabelRole) == roleGrader {
			continue
		}
		if term.Live() {
			return errors.New("worker " + term.Address + " is still running")
		}
		if d.App != nil {
			if tab := term.Label(app.LabelTab); tab != "" {
				errs = append(errs, closeTab(ctx, d.App, tab))
			}
		}
		errs = append(errs, removeTerminal(ctx, d.Core, term.Address))
	}
	return errors.Join(errs...)
}

// roleGrader is the rotor.role of a grader terminal.
const roleGrader = "grader"
