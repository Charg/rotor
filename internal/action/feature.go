package action

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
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
	if err := readiable(f, actor); err != nil {
		return ReadyFeatureResult{}, err
	}
	var res ReadyFeatureResult
	_, ev, err := feature.Transition(root, feature.Request{
		Serial: serial, To: ticket.Ready, Actor: actor,
		Edit: func(f *feature.Feature) error {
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
// The actor is checked by Transition, under the lock.
func readiable(f *feature.Feature, actor ticket.Actor) error {
	if err := feature.Check(f.Kind, f.Status, ticket.Ready, actor); errors.Is(err, feature.ErrNeverMoves) {
		return fmt.Errorf("feature %s %w", f.ID(), err)
	}
	if f.Status != ticket.Draft && f.Status != ticket.Failed {
		return fmt.Errorf("feature %s is %s: only a draft or failed feature can be readied", f.ID(), f.Status)
	}
	p := f.Playbook()
	if missing := feature.MissingSections(f); len(missing) > 0 {
		heads := make([]string, len(missing))
		for i, m := range missing {
			heads[i] = `"## ` + m + `"`
		}
		return fmt.Errorf("feature %s is a %s and its spec has no %s section: add it before readying",
			f.ID(), p.Kind, strings.Join(heads, ", "))
	}
	if p.Tickets == feature.TicketsRequired && len(f.Tickets) == 0 {
		return fmt.Errorf("feature %s has no tickets: a %s needs at least one before it can be readied", f.ID(), p.Kind)
	}
	if p.Tickets == feature.TicketsNone && len(f.Tickets) > 0 {
		return fmt.Errorf("feature %s is a %s and has ticket files: a %s has questions, not tickets; remove its issues/ before readying",
			f.ID(), p.Kind, p.Kind)
	}
	if len(f.SpecTouches) > 0 && len(f.Tickets) > 0 {
		return fmt.Errorf("feature %s has tickets and touches in its spec: touches belong on its tickets; remove them from the spec before readying",
			f.ID())
	}
	if p.NeedsTouches && len(f.Tickets) == 0 && len(f.SpecTouches) == 0 {
		return fmt.Errorf("feature %s is a %s with no tickets and no touches, so its changes would go unchecked: add touches to its spec or write a ticket before readying",
			f.ID(), p.Kind)
	}
	return nil
}

// AnswerFeature records text as the answer to a needs-input feature's question, beside the question
// (in the ticket it was asked on, else in the spec), moves the feature back to in-progress
// (`rotor feature answer`, board key a on a feature row) and relays the answer to its worker as
// Answer does for a ticket: at once if the worker is idle, else saved under ticket.AnswerPath for
// the feature's ticket.FeatureID, for DeliverAnswers or a redispatch. Only the transition can fail
// AnswerFeature; what happened to the relay is in the result.
func AnswerFeature(ctx context.Context, root string, core hc.API, actor ticket.Actor, serial int, text string) (AnswerResult, error) {
	text, err := AnswerText(text)
	if err != nil {
		return AnswerResult{}, err
	}
	f, ev, err := feature.Transition(root, feature.Request{
		Serial: serial, From: ticket.NeedsInput, To: ticket.InProgress, Actor: actor, Detail: text,
		Edit: func(f *feature.Feature) error {
			_, err := feature.RecordAnswer(f, text)
			return err
		},
	})
	if err != nil {
		return AnswerResult{}, err
	}
	return relayAnswer(ctx, root, core, actor, featureRecipient(f), text, ev)
}

// FeatureRelayMessage is what feature serial's worker is sent when its question is answered.
func FeatureRelayMessage(serial int, answer string) string {
	return fmt.Sprintf("rotor: your question on feature %s was answered (it is also under ## Answer in the ticket you asked it on, or in the spec):\n\n%s\n\nThe feature is in progress again: carry on.",
		feature.FormatSerial(serial), answer)
}

func featureRecipient(f *feature.Feature) recipient {
	return recipient{id: ticket.FeatureID(f.Serial), worker: f.Worker, what: "the feature",
		message: func(a string) string { return FeatureRelayMessage(f.Serial, a) }}
}

// FailFeature moves a feature to failed (`rotor feature fail`, board key x on a feature card),
// recording reason in the event log.
func FailFeature(root string, actor ticket.Actor, serial int, reason string) (events.Event, error) {
	_, ev, err := feature.Transition(root, feature.Request{Serial: serial, To: ticket.Failed, Actor: actor, Detail: reason})
	return ev, err
}

// RetryFeature sends a failed feature back to ready with its attempts reset, readying its draft
// tickets with it as ReadyFeature does (board key R on a feature card). It refuses a feature that
// isn't failed: a draft one is readied, not retried.
func RetryFeature(root string, actor ticket.Actor, serial int) (ReadyFeatureResult, error) {
	f, err := feature.Find(root, serial)
	if err != nil {
		return ReadyFeatureResult{}, err
	}
	if f.Status != ticket.Failed {
		return ReadyFeatureResult{}, fmt.Errorf("feature %s is %s, not %s", f.ID(), f.Status, ticket.Failed)
	}
	return ReadyFeature(root, actor, serial)
}
