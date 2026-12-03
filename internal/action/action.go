// Package action is what a person does to a ticket: mark it ready, answer its worker, fail it,
// retry it, focus its worker and read its log; and ready a whole feature (ReadyFeature). The
// `rotor ticket` and `rotor feature` commands and the board's keys both call it, so a key does
// exactly what its command does.
//
// State changes go through internal/ticket transitions. Answer also relays the answer to the
// worker; an answer that can't be relayed at once waits in ticket.AnswerPath until DeliverAnswers
// (run by the reconciler) or a redispatch hands it over.
package action

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/concern"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Ready moves a draft ticket to ready (`rotor ticket ready`, board key r).
func Ready(root string, actor ticket.Actor, id ticket.ID) (events.Event, error) {
	if inbox, err := concern.IsInbox(root, id.Feature); err != nil {
		return events.Event{}, err
	} else if inbox {
		return events.Event{}, fmt.Errorf("ticket %s is a concern in the inbox: it is never readied", id)
	}
	_, ev, err := ticket.Transition(root, ticket.Request{ID: id, From: ticket.Draft, To: ticket.Ready, Actor: actor})
	return ev, err
}

// Fail moves a queued or active ticket to failed, logging reason (`rotor ticket fail`, board key x).
func Fail(root string, actor ticket.Actor, id ticket.ID, reason string) (events.Event, error) {
	_, ev, err := ticket.Transition(root, ticket.Request{ID: id, To: ticket.Failed, Actor: actor, Detail: reason})
	return ev, err
}

// RetryDetail is the event-log detail of a retry.
const RetryDetail = "retry"

// Retry sends a failed ticket back to ready, resetting its attempts (`rotor ticket retry`, board
// key R).
func Retry(root string, actor ticket.Actor, id ticket.ID) (events.Event, error) {
	_, ev, err := ticket.Transition(root, ticket.Request{ID: id, From: ticket.Failed, To: ticket.Ready, Actor: actor, Detail: RetryDetail})
	return ev, err
}

// ErrEmptyAnswer rejects an answer with nothing but whitespace in it.
var ErrEmptyAnswer = errors.New("empty answer")

// AnswerText trims an answer, rejecting an empty one.
func AnswerText(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ErrEmptyAnswer
	}
	return s, nil
}

// AnswerResult says what became of an answer.
type AnswerResult struct {
	// Event is the needs-input → in-progress transition.
	Event events.Event
	// Worker is the worker the answer is for: the ticket's worker field, "" if it has none.
	Worker string
	// Delivered is set when the worker has the answer.
	Delivered bool
	// Waiting says why the answer was saved for later instead.
	Waiting string
	// Unsure is set when the relay failed in a way that may have delivered it all the same: the
	// answer is not sent again (it is in the ticket).
	Unsure bool
}

func (r AnswerResult) String() string {
	if r.Delivered {
		return "answer relayed to worker " + r.Worker
	}
	if r.Unsure {
		return "answer may not have reached worker " + r.Worker + " (" + r.Waiting + "); it is in the ticket and is not sent again"
	}
	return "answer saved for the worker (" + r.Waiting + "); the reconciler delivers it"
}

// Answer records text as the answer to a needs-input ticket's question, moves the ticket back to
// in-progress (`rotor ticket answer`, board key a) and relays the answer to its worker with
// terminal.send if the worker is idle. If the worker is busy or gone, or core is nil (no core to
// talk to), the answer is saved for DeliverAnswers or a redispatch. Only the transition can fail
// Answer; what happened to the relay is in the result.
func Answer(ctx context.Context, root string, core hc.API, actor ticket.Actor, id ticket.ID, text string) (AnswerResult, error) {
	text, err := AnswerText(text)
	if err != nil {
		return AnswerResult{}, err
	}
	t, ev, err := ticket.Transition(root, ticket.Request{
		ID: id, From: ticket.NeedsInput, To: ticket.InProgress, Actor: actor, Detail: text,
		Edit: func(t *ticket.Ticket) error {
			t.AppendSection("Answer", text)
			return nil
		},
	})
	if err != nil {
		return AnswerResult{}, err
	}
	return relayAnswer(ctx, root, core, actor, ticketRecipient(t), text, ev)
}

// relayAnswer saves text as r's waiting answer after any earlier one, relays them to r's worker
// and logs what became of them. ev is the answer's transition.
func relayAnswer(ctx context.Context, root string, core hc.API, actor ticket.Actor, r recipient, text string, ev events.Event) (AnswerResult, error) {
	res := AnswerResult{Event: ev, Worker: r.worker}
	unlock, err := ticket.Lock(root)
	if err != nil {
		return res, err
	}
	defer unlock()
	// An earlier answer may still be waiting: send it along so the worker gets them in order. Save
	// this one after it first, so the relay below sends it from AnswerPath like any waiting answer.
	if _, err := settleWaiting(ctx, root, core, r); err != nil {
		return res, err
	}
	if err := ticket.SaveAnswer(root, r.id, text); err != nil {
		return res, err
	}
	all, err := ticket.PendingAnswer(root, r.id)
	if err != nil {
		return res, err
	}
	res.Waiting, res.Unsure, err = relay(ctx, root, core, r, all)
	res.Delivered = res.Waiting == ""
	return res, errors.Join(err, events.Append(root, events.Event{Ticket: r.id.String(), Actor: string(actor), Detail: res.String()}))
}

// RelayMessage is what a worker is sent when its question is answered.
func RelayMessage(id ticket.ID, answer string) string {
	return fmt.Sprintf("rotor: your question on ticket %s was answered (it is also under ## Answer in the ticket):\n\n%s\n\nThe ticket is in progress again: carry on.", id, answer)
}

// recipient is whose question a waiting answer settles: a ticket's worker, or a feature's (id is
// then ticket.FeatureID).
type recipient struct {
	id     ticket.ID
	worker string
	// what names the ticket or feature in messages: "the ticket", "the feature".
	what    string
	message func(answer string) string
}

func ticketRecipient(t *ticket.Ticket) recipient {
	return recipient{id: t.ID, worker: t.Worker, what: "the ticket",
		message: func(a string) string { return RelayMessage(t.ID, a) }}
}

// relay sends answer, waiting at ticket.AnswerPath, to r's worker if it is ready for input (idle
// or done), and clears it once sent. It returns "" once sent, else why not; the answer keeps
// waiting then, unless unsure. It marks the answer as sending to the worker first (ticket.MarkSending), so that
// rotor stopping between the send and the clear doesn't send it twice (settleWaiting). A send
// refused as busy or gone is unmarked and waits for the next try; a send that failed otherwise
// may have gone in (unsure), so its mark stays and settleWaiting drops it (the answer is in the
// ticket or spec). Hold ticket.Lock(root).
func relay(ctx context.Context, root string, core hc.API, r recipient, answer string) (why string, unsure bool, err error) {
	switch {
	case r.worker == "":
		return r.what + " has no worker", false, nil
	case core == nil:
		return "herdr-core is not reachable", false, nil
	}
	path := ticket.AnswerPath(root, r.id)
	if err := ticket.MarkSending(path, r.worker); err != nil {
		return "relay failed: " + err.Error(), false, err
	}
	sent, err := hc.SendWhenReady(ctx, core, hc.SendParams{Terminal: r.worker, Text: r.message(answer)})
	switch {
	case err != nil:
		return "relay failed: " + err.Error(), true, nil
	case sent.Outcome == hc.SendGone:
		return "worker " + r.worker + " is gone", false, ticket.UnmarkSending(path)
	case sent.Outcome == hc.SendBusy:
		return "worker " + r.worker + " is busy", false, ticket.UnmarkSending(path)
	}
	return "", false, ticket.ClearAnswer(root, r.id)
}

// settleWaiting settles r's waiting answer when an earlier relay marked it as sending and never
// cleared it: if that terminal got it (dispatch.Received) the answer is cleared and settleWaiting
// returns the terminal; if not, the mark is removed and the answer waits as before. Hold
// ticket.Lock(root).
func settleWaiting(ctx context.Context, root string, core hc.API, r recipient) (string, error) {
	path := ticket.AnswerPath(root, r.id)
	target, err := ticket.SendingTo(path)
	if err != nil || target == "" {
		return "", err
	}
	got, err := dispatch.Received(ctx, core, target, r.worker)
	switch {
	case err != nil:
		return "", err
	case got:
		return target, ticket.ClearAnswer(root, r.id)
	}
	return "", ticket.UnmarkSending(path)
}

// Delivery is one waiting answer DeliverAnswers handed over or dropped. Err is set when it was
// meant to and couldn't.
type Delivery struct {
	ID     ticket.ID
	Detail string
	Err    error
}

// DeliverAnswers tries each waiting answer under root once: an in-progress ticket's or feature's
// answer goes to its worker if it's idle and stays waiting if not; an answer for one that has
// moved on is dropped (the answer is in the ticket or spec, and a new worker reads it there). The reconciler runs it
// every pass. It reports what it delivered or dropped, logging each in the event log.
func DeliverAnswers(ctx context.Context, root string, core hc.API) []Delivery {
	ids, err := ticket.PendingAnswers(root)
	if err != nil {
		return []Delivery{{Err: err}}
	}
	var out []Delivery
	for _, id := range ids {
		if d, ok := deliverWaiting(ctx, root, core, id); ok {
			out = append(out, d)
		}
	}
	return out
}

func deliverWaiting(ctx context.Context, root string, core hc.API, id ticket.ID) (Delivery, bool) {
	d := Delivery{ID: id}
	unlock, err := ticket.Lock(root)
	if err != nil {
		d.Err = err
		return d, true
	}
	defer unlock()
	text, err := ticket.PendingAnswer(root, id)
	if err != nil || text == "" {
		d.Err = err
		return d, err != nil
	}
	r, status, err := findRecipient(root, id)
	switch {
	case err != nil:
		d.Detail = "waiting answer dropped: " + err.Error()
	case status != ticket.InProgress:
		d.Detail = "waiting answer dropped: " + r.what + " is " + string(status)
	default:
		sentTo, err := settleWaiting(ctx, root, core, r)
		if err != nil {
			d.Err = err
			return d, true
		}
		if sentTo != "" {
			d.Detail = "answer already relayed to worker " + sentTo
			break
		}
		why, _, err := relay(ctx, root, core, r, text)
		if err != nil {
			d.Err = err
			return d, true
		}
		if why != "" {
			return d, false
		}
		d.Detail = "answer relayed to worker " + r.worker
	}
	d.Err = errors.Join(ticket.ClearAnswer(root, id),
		events.Append(root, events.Event{Ticket: id.String(), Actor: string(ticket.Rotor), Detail: d.Detail}))
	return d, true
}

// findRecipient reads the ticket, or the feature when id is a ticket.FeatureID, whose answer waits
// under id, and its status.
func findRecipient(root string, id ticket.ID) (recipient, ticket.Status, error) {
	if id.IsFeature() {
		f, err := feature.Find(root, id.Feature)
		if err != nil {
			return recipient{}, "", err
		}
		return featureRecipient(f), f.Status, nil
	}
	t, err := ticket.Find(root, id)
	if err != nil {
		return recipient{}, "", err
	}
	return ticketRecipient(t), t.Status, nil
}

// Log returns id's events from evs, oldest first (`rotor ticket log`, board key l). For a
// feature's ticket.FeatureID it returns the feature's events and its tickets'.
func Log(evs []events.Event, id ticket.ID) []events.Event {
	key := id.String()
	var out []events.Event
	for _, e := range evs {
		if e.Ticket == key || id.IsFeature() && strings.HasPrefix(e.Ticket, key+"/") {
			out = append(out, e)
		}
	}
	return out
}

// FormatEvent renders one log entry without its time, which callers show their own way: the
// transition (if any), actor and detail. A multi-line detail keeps its first line.
func FormatEvent(e events.Event) string {
	var parts []string
	if e.From != "" || e.To != "" {
		parts = append(parts, orDash(e.From)+" → "+orDash(e.To))
	}
	who := e.Actor
	if e.Detail != "" {
		d, _, more := strings.Cut(strings.TrimSpace(e.Detail), "\n")
		if more {
			d += " …"
		}
		who += ": " + d
	}
	if who != "" {
		parts = append(parts, who)
	}
	return strings.Join(parts, "  ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Focus shows a worker's terminal in the app (`rotor ticket focus`, board key f). It returns
// headless true, and no error, when there is no app: the caller then attaches to the terminal
// with AttachCommand instead.
func Focus(ctx context.Context, a app.App, terminal string) (headless bool, err error) {
	if terminal == "" {
		return false, errors.New("the ticket has no worker")
	}
	if a == nil {
		return true, nil
	}
	err = a.FocusAgent(ctx, terminal)
	if errors.Is(err, app.ErrUnavailable) {
		return true, nil
	}
	return false, err
}

// AttachCommand is `hc attach <terminal>`, the headless way to look at a worker: it takes over the
// terminal until the user detaches (ctrl+\). hc resolves the core's socket from the same
// environment rotor does. Only attach while a core is known to be running: hc starts one when
// there is none.
func AttachCommand(terminal string) *exec.Cmd {
	return exec.Command("hc", "attach", terminal)
}
