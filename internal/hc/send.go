package hc

import (
	"context"
	"fmt"
)

// SendOutcome is what SendWhenReady did.
type SendOutcome string

// Send outcomes.
const (
	// SendDelivered: the text went in.
	SendDelivered SendOutcome = "delivered"
	// SendBusy: the terminal is live but not ready for input (working, blocked, booting, error).
	SendBusy SendOutcome = "busy"
	// SendGone: the terminal finished or no longer exists.
	SendGone SendOutcome = "gone"
)

// ReadySend reports a SendWhenReady.
type ReadySend struct {
	Outcome SendOutcome
	// Status is the status word: when the text went in (idle or done), or what kept it out ("" when
	// the program hasn't reported one yet).
	Status string
	// Kind is the blocked kind, when busy because blocked.
	Kind string
	// Result is the core's reply, when delivered.
	Result SendResult
}

// String renders r for humans: "delivered", "busy (working)", "busy (blocked: question)", "gone".
func (r ReadySend) String() string {
	if r.Outcome != SendBusy {
		return string(r.Outcome)
	}
	word := r.Status
	if word == "" {
		word = string(PhaseBooting)
	}
	if r.Kind != "" {
		word += ": " + r.Kind
	}
	return fmt.Sprintf("%s (%s)", r.Outcome, word)
}

// SendWhenReady types p.Text into p.Terminal only when its program is ready for input: status idle,
// or done (idle, finished while nobody was looking). It never types into a working, blocked,
// booting or erroring program; p.If is ignored. Busy and gone are outcomes, not errors; the error
// is for anything else the core or the connection fails with.
//
// terminal.send's `if` matches one word exactly and accepts only idle or working, so a done
// program can't be named in it: SendWhenReady sends with `if: idle`, and when the core refuses,
// checks the status and sends without `if` only if it is done. The core still refuses a blocked
// program then; one that goes working in between gets the text queued, as a typed message would.
func SendWhenReady(ctx context.Context, api API, p SendParams) (ReadySend, error) {
	p.If = StatusIdle
	r, err := api.Send(ctx, p)
	if !refused(err) {
		return settle(r, err)
	}
	t, err := api.Get(ctx, p.Terminal)
	if out, done := busyOrGone(t, err); done {
		return out, errOf(err)
	}
	// Done: send without the condition. Idle: it went idle since the refusal, so try once more on
	// condition.
	if t.Status.State == StatusDone {
		p.If = ""
	}
	r, err = api.Send(ctx, p)
	if !refused(err) {
		return settle(r, err)
	}
	t, err = api.Get(ctx, p.Terminal)
	if out, done := busyOrGone(t, err); done {
		return out, errOf(err)
	}
	// Ready again already, but refused twice in a row: report busy and let the caller retry.
	return ReadySend{Outcome: SendBusy, Status: t.Status.State}, nil
}

// refused reports whether a send was turned away because of the program's status.
func refused(err error) bool {
	return IsKind(err, KindStatusMismatch) || IsKind(err, KindBlocked)
}

// settle maps a send that wasn't refused for its status.
func settle(r SendResult, err error) (ReadySend, error) {
	switch {
	case err == nil:
		return ReadySend{Outcome: SendDelivered, Status: r.Status, Result: r}, nil
	case gone(err):
		return ReadySend{Outcome: SendGone}, nil
	default:
		return ReadySend{}, err
	}
}

// busyOrGone classifies a terminal.get after a refused send. It reports false, with a zero
// ReadySend, when t is ready (idle or done) and a send is worth another try.
func busyOrGone(t Terminal, err error) (ReadySend, bool) {
	switch {
	case gone(err):
		return ReadySend{Outcome: SendGone}, true
	case err != nil:
		return ReadySend{}, true
	case !t.Live():
		return ReadySend{Outcome: SendGone}, true
	case t.Status == nil:
		return ReadySend{Outcome: SendBusy}, true
	case t.Status.State == StatusIdle, t.Status.State == StatusDone:
		return ReadySend{}, false
	}
	return ReadySend{Outcome: SendBusy, Status: t.Status.State, Kind: t.Status.Kind}, true
}

// errOf passes on a real failure, dropping the kinds SendWhenReady reports as outcomes.
func errOf(err error) error {
	if err == nil || gone(err) {
		return nil
	}
	return err
}

func gone(err error) bool { return IsKind(err, KindNotFound) || IsKind(err, KindFinished) }
