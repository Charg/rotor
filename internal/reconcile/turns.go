package reconcile

import (
	"errors"
	"fmt"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// WatchTurns is the kind of the outcome a pass reports when checking its agents' idle turns for
// API refusals failed (watchTurns).
const WatchTurns Kind = "watch-turns"

// watchTurns checks the turn of every agent terminal of the project (worker, grader, reviewer,
// judge) that is idle, through limit.Check, which reads its recorded session's transcript once per
// turn and raises the account hold for a refusal. It then forgets the checked turns of terminals
// the core no longer has.
func (r *Reconciler) watchTurns(s State) error {
	data := r.data()
	var errs []error
	known := map[string]bool{}
	for _, term := range s.Terminals {
		known[term.Address] = true
		a, ok := agentOf(data, term)
		if !ok {
			continue
		}
		if _, _, err := limit.Check(data, a, limit.BackoffFor(r.Config), r.now()); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a, err))
		}
	}
	errs = append(errs, limit.Prune(data, func(addr string) bool { return known[addr] }))
	return errors.Join(errs...)
}

// agentOf is term as a limit.Agent, with the session its record holds, when it is an idle agent
// whose record names it: a job's worker (dispatch.Record), grader (grade.Record) or reviewer or
// judge (review.Record). ok is false for anything else.
func agentOf(data string, term hc.Terminal) (limit.Agent, bool) {
	if !term.Live() || term.LiveState().Phase != hc.PhaseIdle || term.Turn == 0 {
		return limit.Agent{}, false
	}
	serial, err := job.ParseSerial(term.Job())
	if err != nil {
		return limit.Agent{}, false
	}
	a := limit.Agent{Terminal: term.Address, Role: term.Label(hc.LabelRole), Job: term.Job(), Turn: term.Turn}
	var recorded string
	switch a.Role {
	case hc.RoleWorker:
		rec, err := dispatch.LoadRecord(data, ticket.JobID(serial))
		if err != nil {
			return limit.Agent{}, false
		}
		recorded, a.Session = rec.Terminal, rec.Session
	case hc.RoleGrader:
		a.Subject = term.Label(hc.LabelGrades)
		id, err := ticket.ParseID(a.Subject)
		if err != nil {
			return limit.Agent{}, false
		}
		rec, err := grade.LoadGraderRecord(data, id)
		if err != nil {
			return limit.Agent{}, false
		}
		recorded, a.Session = rec.Terminal, rec.Session
	case hc.RoleReviewer, hc.RoleJudge:
		a.Subject = term.Label(hc.LabelReviewer)
		rec, err := review.LoadRecord(data, serial, a.Subject)
		if err != nil {
			return limit.Agent{}, false
		}
		recorded, a.Session = rec.Terminal, rec.Session
	default:
		return limit.Agent{}, false
	}
	return a, recorded == term.Address
}
