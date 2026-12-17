package reconcile

import (
	"context"
	"errors"
	"fmt"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ticket"
)

// ResumeAgents is the kind of the outcome a pass reports when telling the agents a lifted hold
// interrupted to carry on failed (resumeAgents).
const ResumeAgents Kind = "resume-agents"

// resumeAgents tells each agent the account hold interrupted to carry on, once the hold no longer
// holds (past its lift time, or cleared by rotor resume): a live, idle one gets limit.ResumeNote
// through hc.SendWhenReady, marked as sending first so a restart never sends it twice; one whose
// terminal is gone is forgotten; one that is working again (a person typed into it) is only
// watched. Each told agent is watched for its next idle turn (limit.Resumed, Check). Once none is
// left to tell, the hold is lowered (limit.Lower). A busy agent is tried again next pass.
func (r *Reconciler) resumeAgents(ctx context.Context, s State) error {
	data := r.data()
	l, err := limit.Read(data)
	if err != nil || !l.Lifted(r.now()) {
		return err
	}
	byAddr := map[string]hc.Terminal{}
	for _, t := range s.Terminals {
		byAddr[t.Address] = t
	}
	note := limit.ResumeNote(l)
	told, gone := 0, 0
	var errs []error
	for _, a := range l.Interrupted {
		term, ok := byAddr[a.Terminal]
		switch {
		case a.Sending:
			// A pass before a restart sent it, or tried to: never send twice.
			errs = append(errs, limit.Resumed(data, a.Terminal, a.Turn))
			told++
			continue
		case !ok || !term.Live():
			errs = append(errs, limit.Gone(data, a.Terminal))
			gone++
			continue
		case term.LiveState().Phase != hc.PhaseIdle:
			errs = append(errs, limit.Resumed(data, a.Terminal, term.Turn))
			told++
			continue
		}
		if err := limit.MarkSending(data, a.Terminal, true); err != nil {
			errs = append(errs, err)
			continue
		}
		sent, err := hc.SendWhenReady(ctx, r.Core, hc.SendParams{Terminal: a.Terminal, Text: note})
		switch {
		case err != nil || sent.Outcome == hc.SendBusy:
			if err == nil {
				err = fmt.Errorf("it is %s", sent)
			}
			errs = append(errs, fmt.Errorf("tell %s to carry on: %w", a, err), limit.MarkSending(data, a.Terminal, false))
		case sent.Outcome == hc.SendGone:
			errs = append(errs, limit.Gone(data, a.Terminal))
			gone++
		default:
			errs = append(errs, limit.Resumed(data, a.Terminal, sent.Result.Turn))
			told++
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return limit.Lower(data, told, gone, r.now())
}

// replaced records, after a Replace, that job id's bricked worker gave way to the one its record
// now names (limit.Replaced), watched from the turn its terminal is at.
func (r *Reconciler) replaced(ctx context.Context, id ticket.ID, old string) error {
	rec, err := dispatch.LoadRecord(r.data(), id)
	if err != nil {
		return err
	}
	var turn uint64
	if term, err := r.Core.Get(ctx, rec.Terminal); err == nil {
		turn = term.Turn
	}
	return limit.Replaced(r.data(), old, rec.Terminal, rec.Session, turn)
}
