package action

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// DoneGoal is the director's "the goal is met" (`rotor goal done`): active goal slug moves to confirm when
// its done is confirm (a person then accepts or reopens it) and to done when it is director. With a
// measure set, the last measure must meet done_when; without one the director's call stands
// (goal.Transition checks both). Only the director may: the rules refuse any other actor.
func DoneGoal(data string, actor ticket.Actor, slug, summary string) (events.Event, error) {
	g, err := goal.Load(data, slug)
	if err != nil {
		return events.Event{}, err
	}
	to := goal.Confirm
	if g.DoneMode() == goal.DoneDirector {
		to = goal.Done
	}
	_, ev, err := goal.Transition(data, goal.Request{
		Slug: slug, From: goal.Active, To: to, Actor: actor, Detail: strings.TrimSpace(summary),
	})
	return ev, err
}

// AcceptGoal is a person's acceptance of a goal the director proposed done (`rotor goal accept`): confirm
// → done, its measure, when set, still meeting done_when. The caller checks PersonOnly.
func AcceptGoal(data string, actor ticket.Actor, slug string) (events.Event, error) {
	_, ev, err := goal.Transition(data, goal.Request{Slug: slug, From: goal.Confirm, To: goal.Done, Actor: actor})
	return ev, err
}

// ReopenGoal is a person's "not done yet" (`rotor goal reopen --note`): confirm → active, with note
// appended to steering.md (goal.WriteNote) in the same transition, for the director's next tick. The
// note is required. The caller checks PersonOnly.
func ReopenGoal(data string, actor ticket.Actor, slug, note string) (events.Event, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return events.Event{}, errors.New("give a --note saying what is still missing: it goes to the director as a steering note")
	}
	_, ev, err := goal.Transition(data, goal.Request{
		Slug: slug, From: goal.Confirm, To: goal.Active, Actor: actor, Detail: "note: " + note,
		Edit: func(g *goal.Goal) error {
			_, err := goal.WriteNote(g, note, time.Now())
			return err
		},
	})
	return ev, err
}

// AbandonDetail is the failure detail of a goal's ready job that AbandonGoal fails.
const AbandonDetail = "goal abandoned"

// AbandonResult says what AbandonGoal did.
type AbandonResult struct {
	// Event is the goal's transition to abandoned.
	Event events.Event
	// Parked are the never-dispatched ready jobs moved back to draft; Failed the ready jobs
	// dispatched before, failed with AbandonDetail.
	Parked, Failed []string
	// Skipped notes a ready job neither move could make (it moved meanwhile): left as it is.
	Skipped []string
}

func (r AbandonResult) String() string {
	s := fmt.Sprintf("%s: %s → %s", r.Event.Ticket, r.Event.From, r.Event.To)
	if len(r.Parked) > 0 {
		s += "; parked " + strings.Join(r.Parked, ", ")
	}
	if len(r.Failed) > 0 {
		s += "; failed " + strings.Join(r.Failed, ", ") + " (" + AbandonDetail + ")"
	}
	if len(r.Skipped) > 0 {
		s += "; left " + strings.Join(r.Skipped, "; ")
	}
	return s
}

// AbandonGoal gives goal slug up (`rotor goal abandon`): the goal moves to abandoned (no more ticks), then
// each of its ready jobs stops: one never dispatched is parked (ParkJob, ready → draft) and one
// dispatched before is failed with AbandonDetail (FailJob, its branch kept for a retry). Its draft,
// running and merging jobs are left alone: those running or merging finish normally. A job either
// move refuses (it was dispatched meanwhile) is noted in Skipped, not an error. The caller checks
// PersonOnly.
func AbandonGoal(data string, actor ticket.Actor, slug string) (AbandonResult, error) {
	var res AbandonResult
	_, ev, err := goal.Transition(data, goal.Request{Slug: slug, To: goal.Abandoned, Actor: actor})
	res.Event = ev
	if err != nil {
		return res, err
	}
	store, err := job.Load(data)
	if err != nil {
		return res, err
	}
	evs, err := events.Read(data)
	if err != nil {
		return res, err
	}
	for _, f := range store.Jobs {
		if f.Goal != slug || f.Status != ticket.Ready {
			continue
		}
		if job.Dispatched(evs, f.Serial) {
			if _, err := FailJob(data, actor, f.Serial, AbandonDetail); err != nil {
				res.Skipped = append(res.Skipped, f.ID()+": "+err.Error())
				continue
			}
			res.Failed = append(res.Failed, f.ID())
			continue
		}
		if _, err := ParkJob(data, actor, f.Serial); err != nil {
			res.Skipped = append(res.Skipped, f.ID()+": "+err.Error())
			continue
		}
		res.Parked = append(res.Parked, f.ID())
	}
	return res, nil
}
