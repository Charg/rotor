package dispatch

import (
	"context"
	"errors"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Received reports whether terminal target already has a carried-over text that was marked as
// being sent to it (ticket.MarkSending) and never cleared, because rotor stopped between the send
// and the clear. worker is the ticket's recorded worker.
//
// The mark goes down right before the send, so the send may or may not have happened. Sending
// at most once beats sending twice: the text counts as received when target is the recorded
// worker, or is (or was) a terminal past boot. It counts as not received only when target never
// came up: it is not in core, or is live and still booting.
func Received(ctx context.Context, core hc.API, target, worker string) (bool, error) {
	if target == worker {
		return true, nil
	}
	if core == nil {
		return false, errors.New("herdr-core is not reachable to tell whether " + target + " got it")
	}
	term, err := core.Get(ctx, target)
	switch {
	case hc.IsKind(err, hc.KindNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return !term.Live() || term.LiveState().Phase != hc.PhaseBooting, nil
}

// settleCarryover settles the carried-over texts of id (a ticket, or a feature's ticket.FeatureID)
// that an earlier start marked as sending and didn't clear: one its recorded worker received is
// cleared, one it never received is unmarked so this start sends it.
func (d *Dispatcher) settleCarryover(ctx context.Context, id ticket.ID, worker string) error {
	root := d.root()
	for _, c := range []struct {
		path  string
		clear func(string, ticket.ID) error
	}{
		{ticket.FeedbackPath(root, id), ticket.ClearFeedback},
		{ticket.AnswerPath(root, id), ticket.ClearAnswer},
	} {
		target, err := ticket.SendingTo(c.path)
		if err != nil {
			return err
		}
		if target == "" {
			continue
		}
		got, err := Received(ctx, d.Core, target, worker)
		if err != nil {
			return err
		}
		if got {
			err = c.clear(root, id)
		} else {
			err = ticket.UnmarkSending(c.path)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
