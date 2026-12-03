// Package action is what a person does to a ticket: mark it ready, answer its worker, fail it,
// retry it, focus its worker and read its log. The `rotor ticket` commands and the board's keys
// both call it, so a key does exactly what its command does.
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
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Ready moves a draft ticket to ready (`rotor ticket ready`, board key r).
func Ready(root string, actor ticket.Actor, id ticket.ID) (events.Event, error) {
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
}

func (r AnswerResult) String() string {
	if r.Delivered {
		return "answer relayed to worker " + r.Worker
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
	res := AnswerResult{Event: ev, Worker: t.Worker}
	unlock, err := ticket.Lock(root)
	if err != nil {
		return res, err
	}
	defer unlock()
	// An earlier answer may still be waiting: send it along so the worker gets them in order.
	waiting, err := ticket.PendingAnswer(root, id)
	if err != nil {
		return res, err
	}
	all := text
	if waiting != "" {
		all = waiting + "\n\n" + text
	}
	res.Waiting = deliver(ctx, core, t, all)
	res.Delivered = res.Waiting == ""
	if res.Delivered {
		err = ticket.ClearAnswer(root, id)
	} else {
		err = ticket.SaveAnswer(root, id, text)
	}
	return res, errors.Join(err, events.Append(root, events.Event{Ticket: id.String(), Actor: string(actor), Detail: res.String()}))
}

// RelayMessage is what a worker is sent when its question is answered.
func RelayMessage(id ticket.ID, answer string) string {
	return fmt.Sprintf("rotor: your question on ticket %s was answered (it is also under ## Answer in the ticket):\n\n%s\n\nThe ticket is in progress again: carry on.", id, answer)
}

// deliver sends answer to t's worker if it is idle. It returns "" once sent, else why not.
func deliver(ctx context.Context, core hc.API, t *ticket.Ticket, answer string) string {
	switch {
	case t.Worker == "":
		return "the ticket has no worker"
	case core == nil:
		return "herdr-core is not reachable"
	}
	p := hc.SendParams{Terminal: t.Worker, Text: RelayMessage(t.ID, answer), If: hc.StatusIdle}
	_, err := core.Send(ctx, p)
	if hc.IsKind(err, hc.KindStatusMismatch) {
		// "done" is idle that nobody has looked at yet, but `if` matches the word exactly: check it
		// and send without the condition. The core still refuses a blocked program.
		if term, gerr := core.Get(ctx, t.Worker); gerr == nil && term.Live() && term.Status != nil && term.Status.State == hc.StatusDone {
			p.If = ""
			_, err = core.Send(ctx, p)
		}
	}
	switch {
	case err == nil:
		return ""
	case hc.IsKind(err, hc.KindNotFound), hc.IsKind(err, hc.KindFinished):
		return "worker " + t.Worker + " is gone"
	case hc.IsKind(err, hc.KindStatusMismatch), hc.IsKind(err, hc.KindBlocked):
		return "worker " + t.Worker + " is busy"
	default:
		return "relay failed: " + err.Error()
	}
}

// Delivery is one waiting answer DeliverAnswers handed over or dropped. Err is set when it was
// meant to and couldn't.
type Delivery struct {
	ID     ticket.ID
	Detail string
	Err    error
}

// DeliverAnswers tries each waiting answer under root once: an in-progress ticket's answer goes to
// its worker if it's idle and stays waiting if not; an answer for a ticket that has moved on is
// dropped (the answer is in the ticket, and a new worker reads it there). The reconciler runs it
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
	t, err := ticket.Find(root, id)
	switch {
	case err != nil:
		d.Detail = "waiting answer dropped: " + err.Error()
	case t.Status != ticket.InProgress:
		d.Detail = "waiting answer dropped: the ticket is " + string(t.Status)
	default:
		if why := deliver(ctx, core, t, text); why != "" {
			return d, false
		}
		d.Detail = "answer relayed to worker " + t.Worker
	}
	d.Err = errors.Join(ticket.ClearAnswer(root, id),
		events.Append(root, events.Event{Ticket: id.String(), Actor: string(ticket.Rotor), Detail: d.Detail}))
	return d, true
}

// Log returns id's events from evs, oldest first (`rotor ticket log`, board key l).
func Log(evs []events.Event, id ticket.ID) []events.Event {
	var out []events.Event
	for _, e := range evs {
		if e.Ticket == id.String() {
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
