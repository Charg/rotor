package dispatch

import (
	"context"
	"errors"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// clearWorkers removes the dead worker terminals of id (a job's ticket.JobID)
// and closes their tabs, so a new worker can take the name: the one in the worker record, the one
// at worker (the recorded address), and any other non-grader terminal labelled with id. It refuses
// while one of them is still live: only a dead worker is replaced.
//
// With all (a resumed retry) it closes every terminal labelled with id, graders, reviewers and the
// judge too (Terminal.Judges), live ones included: the person's retry is the consent. A shaping
// session (Terminal.Shapes) is never closed.
func (d *Dispatcher) clearWorkers(ctx context.Context, id ticket.ID, worker string, all bool) error {
	data := d.data()
	rec, err := LoadRecord(data, id)
	if err != nil {
		return err
	}
	terms, err := hc.ListJob(ctx, d.Core, hc.ListParams{All: true, Labels: map[string]string{hc.LabelProject: d.Config.Project}}, id.String())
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
	add(worker, "")
	for _, term := range terms {
		if (all || term.Label(hc.LabelRole) != hc.RoleGrader) && !term.Shapes() {
			add(term.Address, term.Label(app.LabelTab))
		}
	}
	for _, addr := range addrs {
		if all {
			break
		}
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
	return removeRecord(data, id)
}

// labels are the labels a new terminal of id, a job's ticket.JobID, carries: the project's and
// the job's. Look its terminals up with hc.ListJob.
func (d *Dispatcher) labels(id ticket.ID) map[string]string {
	return map[string]string{hc.LabelProject: d.Config.Project, hc.LabelJob: id.String()}
}
