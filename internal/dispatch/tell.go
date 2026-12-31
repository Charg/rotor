package dispatch

import (
	"context"
	"errors"
	"fmt"

	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/job"
)

// Told is how Tell delivered a message.
type Told string

// Tell outcomes.
const (
	// Typed: the agent was ready for input and the text was typed into its terminal.
	Typed Told = "typed"
	// Queued: the agent was busy (working, blocked, booting), so the text went to the job's inbox,
	// which the agent's hooks hand over at its next tool call or when it tries to end its turn.
	Queued Told = "queued"
	// Gone: the agent's terminal finished or no longer exists; nothing was delivered.
	Gone Told = "gone"
	// Parked: the job's goal is held (TellJob), so nothing was sent: the caller parks the text as
	// the job's waiting feedback (ticket.SaveFeedback), delivered once the goal is active again.
	Parked Told = "parked"
)

// Delivered reports whether the message reached the agent, typed or in its inbox.
func (t Told) Delivered() bool { return t == Typed || t == Queued }

// QueuedDetail is the event detail's note for what (feedback, findings, an answer) that Tell
// queued in worker's inbox.
func QueuedDetail(worker, what string) string {
	return "worker " + worker + " is working, " + what + " queued in its inbox"
}

// ParkedDetail is the event detail's note for what (feedback, findings) a send-back parked because
// the job's goal is held.
func ParkedDetail(goalSlug, what string) string {
	return "goal " + goalSlug + " held, " + what + " parked until it resumes"
}

// TellJob tells job f's worker a send-back's text (Tell), unless f's goal is held: then it sends
// nothing and reports Parked, and the caller parks the text (ticket.SaveFeedback). It reports Gone
// when f has no worker or there is no core (nil) to reach it through.
func TellJob(ctx context.Context, core hc.API, data string, f *job.Job, text string) (Told, error) {
	if _, held, err := goal.Holding(data, f.Goal); err != nil {
		return "", fmt.Errorf("read goal %s: %w", f.Goal, err)
	} else if held {
		return Parked, nil
	}
	if f.Worker == "" || core == nil {
		return Gone, nil
	}
	return Tell(ctx, core, data, f.Serial, f.Worker, text)
}

// TellPending points job serial's worker at terminal to the messages waiting in the job's inbox,
// for a worker that went idle with mail its hooks never handed over (a message queued as its turn
// ended). It moves them to delivered first, then types inbox.Note naming them, so a restart never
// points at them twice; when the worker turns out busy or gone, or the send fails, it moves them
// back to pending (busy: its hooks hand them over; gone: the next worker's do). It returns how
// many it pointed at (0 with nothing waiting, Told "") and how it went.
func TellPending(ctx context.Context, core hc.API, data string, serial int, terminal string) (int, Told, error) {
	dir := inbox.Dir(data, serial)
	names, err := inbox.Pending(dir)
	if err != nil || len(names) == 0 {
		return 0, "", err
	}
	paths, err := inbox.Deliver(dir, names)
	if err != nil {
		return 0, "", errors.Join(err, inbox.Undeliver(dir, names[:len(paths)]))
	}
	sent, err := hc.SendWhenReady(ctx, core, hc.SendParams{Terminal: terminal, Text: inbox.Note(paths)})
	switch {
	case err != nil:
		return 0, "", errors.Join(err, inbox.Undeliver(dir, names))
	case sent.Outcome == hc.SendGone:
		return 0, Gone, inbox.Undeliver(dir, names)
	case sent.Outcome == hc.SendBusy:
		return 0, Queued, inbox.Undeliver(dir, names)
	}
	return len(names), Typed, nil
}

// Tell messages job serial's live worker at terminal: the one way to message a working agent. An
// idle (or done) agent gets text typed in (hc.SendWhenReady); a busy one gets it in the job's
// inbox (inbox.Dir under data); a gone one gets nothing. The error is for a failure of the core or
// the inbox, never for a busy or gone agent.
func Tell(ctx context.Context, core hc.API, data string, serial int, terminal, text string) (Told, error) {
	sent, err := hc.SendWhenReady(ctx, core, hc.SendParams{Terminal: terminal, Text: text})
	if err != nil {
		return "", err
	}
	switch sent.Outcome {
	case hc.SendDelivered:
		return Typed, nil
	case hc.SendGone:
		return Gone, nil
	}
	if _, err := inbox.Write(inbox.Dir(data, serial), text); err != nil {
		return "", fmt.Errorf("queue the message for %s (%s): %w", terminal, sent, err)
	}
	return Queued, nil
}
