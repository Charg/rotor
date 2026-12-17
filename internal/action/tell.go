package action

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// TellerOnly refuses a job's worker, grader, reviewer or judge: only a person, mgmt or a goal
// director (on its own jobs, DirectorMay) steers a job's worker with rotor job tell. getenv is
// os.Getenv; a worker has $ROTOR_JOB, a judging agent $ROTOR_GRADING.
func TellerOnly(getenv func(string) string) error {
	for _, v := range []string{dispatch.EnvJob, grade.EnvGrading} {
		if getenv(v) != "" {
			return fmt.Errorf("only a person, mgmt or a goal director may tell a job's worker: $%s is set, so this is a job's agent", v)
		}
	}
	return nil
}

// Tellable reports why job f's worker can't be told anything, or nil: a draft, ready or done job
// has no worker to steer (edit its spec instead), nor has a superseded one, and the concern inbox
// never has one.
func Tellable(f *job.Job) error {
	switch {
	case job.IsInbox(f):
		return fmt.Errorf("job %s is the concern inbox: it has no worker", f.ID())
	case f.Status == ticket.Draft, f.Status == ticket.Ready, f.Status == ticket.Done, f.Status == ticket.Superseded:
		return fmt.Errorf("job %s is %s: it has no worker to tell", f.ID(), f.Status)
	}
	return nil
}

// Who a message comes from, in TellMessage.
const (
	TellFromPerson   = "the person running this job"
	TellFromMgmt     = "mgmt"
	TellFromDirector = "the goal director"
)

// TellMessage is what job serial's worker is sent for a message text from from ("the person
// running this job", "mgmt").
func TellMessage(serial int, from, text string) string {
	return fmt.Sprintf("rotor: a message about job %s from %s (rotor job tell). It outranks your plan:\n\n%s",
		job.FormatSerial(serial), from, text)
}

// TellResult says what became of a message.
type TellResult struct {
	// Worker is the job's recorded worker, "" if it has none.
	Worker string
	// Told is how it went: typed, queued in the job's inbox, or gone (saved for the next worker).
	Told dispatch.Told
}

func (r TellResult) String() string {
	switch r.Told {
	case dispatch.Typed:
		return "typed into worker " + r.Worker
	case dispatch.Queued:
		return "queued in worker " + r.Worker + "'s inbox: it is working"
	}
	if r.Worker == "" {
		return "gone: the job has no worker; saved for the next worker"
	}
	return "gone: worker " + r.Worker + " is gone; saved for the next worker"
}

// TellJob sends text from from to job serial's worker (`rotor job tell`, board key T) through
// dispatch.Tell: typed when it is idle, queued in the job's inbox when it is working. A job with no
// live worker gets it as waiting feedback (after any already waiting), which the next worker's
// first prompt carries. It logs an event with the outcome and the text. actor is ticket.Human (a
// person or mgmt) or ticket.Director (a goal director's tick, on a job it created: the caller
// checks DirectorMay with VerbTell). core must be reachable: without it rotor can't tell a live
// worker from a gone one.
func TellJob(ctx context.Context, data string, core hc.API, actor ticket.Actor, serial int, from, text string) (TellResult, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return TellResult{}, errors.New("empty message")
	}
	if actor != ticket.Human && actor != ticket.Director {
		return TellResult{}, fmt.Errorf("only a person, mgmt or a goal director may tell a job's worker, not the %s", actor)
	}
	if core == nil {
		return TellResult{}, errors.New("herdr-core is not reachable")
	}
	f, err := job.Find(data, serial)
	if err != nil {
		return TellResult{}, err
	}
	if err := Tellable(f); err != nil {
		return TellResult{}, err
	}
	msg := TellMessage(serial, from, text)
	res := TellResult{Worker: f.Worker, Told: dispatch.Gone}
	if f.Worker != "" {
		if res.Told, err = dispatch.Tell(ctx, core, data, serial, f.Worker, msg); err != nil {
			return res, err
		}
	}
	if res.Told == dispatch.Gone {
		if err := saveFeedbackAfter(data, ticket.JobID(serial), msg); err != nil {
			return res, err
		}
	}
	return res, events.Append(data, events.Event{Ticket: f.ID(), Actor: string(actor), Detail: "tell: " + res.String() + ": " + text})
}

// saveFeedbackAfter saves text as id's waiting feedback, after any feedback already waiting.
func saveFeedbackAfter(data string, id ticket.ID, text string) error {
	unlock, err := ticket.Lock(data)
	if err != nil {
		return err
	}
	defer unlock()
	waiting, err := ticket.PendingFeedback(data, id)
	if err != nil {
		return err
	}
	if waiting != "" {
		text = strings.TrimRight(waiting, "\n") + "\n\n" + text
	}
	return ticket.SaveFeedback(data, id, text)
}
