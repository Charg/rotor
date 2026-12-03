package dispatch

import (
	"context"
	"errors"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// clearWorkers removes t's dead worker terminals and closes their tabs, so a new worker can take
// the name: the one in the worker record, the one at t.Worker, and any other non-grader terminal
// labelled with the ticket. It refuses while one of them is still live: only a dead worker is
// replaced.
func (d *Dispatcher) clearWorkers(ctx context.Context, t *ticket.Ticket) error {
	root := d.root()
	rec, err := LoadRecord(root, t.ID)
	if err != nil {
		return err
	}
	terms, err := d.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: d.Config.Project, hc.LabelTicket: t.ID.String(),
	}})
	if err != nil {
		return err
	}
	tabOf := map[string]string{}
	var addrs []string
	add := func(addr, tab string) {
		if addr == "" {
			return
		}
		if _, ok := tabOf[addr]; !ok {
			addrs = append(addrs, addr)
		}
		if tab != "" {
			tabOf[addr] = tab
		}
	}
	add(rec.Terminal, rec.Tab)
	add(t.Worker, "")
	for _, term := range terms {
		if term.Label(hc.LabelRole) != hc.RoleGrader {
			add(term.Address, term.Label(app.LabelTab))
		}
	}
	for _, addr := range addrs {
		term, err := d.Core.Get(ctx, addr)
		switch {
		case hc.IsKind(err, hc.KindNotFound):
		case err != nil:
			return err
		case term.Live():
			return errors.New("worker " + addr + " is still running")
		}
	}
	var errs []error
	for _, addr := range addrs {
		errs = append(errs, app.CloseTerminalTab(ctx, d.App, d.Core, addr, tabOf[addr]))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return removeRecord(root, t.ID)
}
