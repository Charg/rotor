package action

import (
	"fmt"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// ReadyFeatureResult says what ReadyFeature moved.
type ReadyFeatureResult struct {
	// Event is the feature's transition to ready.
	Event events.Event
	// Tickets are the draft tickets readied with it.
	Tickets []ticket.ID
}

func (r ReadyFeatureResult) String() string {
	s := "s"
	if len(r.Tickets) == 1 {
		s = ""
	}
	return fmt.Sprintf("%s: %s → %s (%d draft ticket%s readied)", r.Event.Ticket, r.Event.From, r.Event.To, len(r.Tickets), s)
}

// ReadyFeature moves a draft or failed feature to ready together with every draft ticket in it,
// in one update under the ticket lock (`rotor feature ready`, board key r on a feature row). Done
// and already ready tickets are left alone. The concern inbox is never readied. Each readied
// ticket and the feature get an event in the log.
func ReadyFeature(root string, actor ticket.Actor, serial int) (ReadyFeatureResult, error) {
	// Check here for a clear refusal; Transition checks the move again under the lock.
	f, err := feature.Find(root, serial)
	if err != nil {
		return ReadyFeatureResult{}, err
	}
	if err := readiable(f); err != nil {
		return ReadyFeatureResult{}, err
	}
	var res ReadyFeatureResult
	_, ev, err := feature.Transition(root, feature.Request{
		Serial: serial, To: ticket.Ready, Actor: actor,
		Edit: func(f *feature.Feature) error {
			if f.Kind == feature.KindInbox {
				return errInbox(f)
			}
			var drafts []*ticket.Ticket
			for _, t := range f.Tickets {
				if t.Status != ticket.Draft {
					continue
				}
				if err := ticket.Check(t.Status, ticket.Ready, actor); err != nil {
					return fmt.Errorf("ticket %s: %w", t.ID, err)
				}
				drafts = append(drafts, t)
			}
			for _, t := range drafts {
				t.SetStatus(ticket.Ready)
				if err := ticket.WriteFile(t); err != nil {
					return err
				}
				res.Tickets = append(res.Tickets, t.ID)
				if err := events.Append(root, events.Event{
					TS: time.Now().UTC(), Ticket: t.ID.String(), From: string(ticket.Draft),
					To: string(ticket.Ready), Actor: string(actor), Detail: "readied with feature " + f.ID(),
				}); err != nil {
					return fmt.Errorf("ticket %s written but event not logged: %w", t.ID, err)
				}
			}
			return nil
		},
	})
	res.Event = ev
	return res, err
}

// readiable refuses a feature ReadyFeature must not move, saying why.
func readiable(f *feature.Feature) error {
	switch {
	case f.Kind == feature.KindInbox:
		return errInbox(f)
	case f.Status != ticket.Draft && f.Status != ticket.Failed:
		return fmt.Errorf("feature %s is %s: only a draft or failed feature can be readied", f.ID(), f.Status)
	}
	return nil
}

func errInbox(f *feature.Feature) error {
	return fmt.Errorf("feature %s is the concern inbox: it is never readied", f.ID())
}
