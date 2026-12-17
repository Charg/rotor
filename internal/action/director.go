package action

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

// Verb is what a command does to a job, for DirectorMay.
type Verb string

// The verbs DirectorMay judges.
const (
	VerbReady     Verb = "ready"
	VerbRetry     Verb = "retry" // with or without --fresh
	VerbPark      Verb = "park"
	VerbSupersede Verb = "supersede"
	VerbEdit      Verb = "edit" // its spec or tickets, a ticket readied, its dependencies (rotor job relate)
	VerbFail      Verb = "fail"
)

// IsDirector reports whether the caller is a goal director's tick: $ROTOR_ROLE is director and
// $ROTOR_JOB unset (a worker is a worker whatever its role says). getenv is os.Getenv.
func IsDirector(getenv func(string) string) bool {
	return getenv(role.Env) == role.Director && getenv(dispatch.EnvJob) == ""
}

// OwnJob reports whether f is one the director of goal created: its goal is goal and its
// created_by is set (job.New stamps "tick <n>").
func OwnJob(f *job.Job, goal string) bool {
	return goal != "" && f.Goal == goal && f.CreatedBy != ""
}

// DirectorMay refuses a goal director's tick a verb on a job it may not do it to. It allows ready,
// retry, park, supersede and edit only on its own jobs (OwnJob with $ROTOR_GOAL), and fail on
// none: on other jobs of its goal it may only point its own jobs at them (rotor job relate) and
// raise concerns. Anyone else passes. Like PersonOnly it is a guard against a director acting
// outside its jobs by mistake, not security; the rule tables (job.RulesFor) still allow the
// director only its moves, and never a waive.
func DirectorMay(getenv func(string) string, f *job.Job, verb Verb) error {
	if !IsDirector(getenv) {
		return nil
	}
	if verb == VerbFail {
		return fmt.Errorf("a goal director never fails a job (job %s): raise a concern with rotor concern, or supersede a failed job of its own", f.ID())
	}
	g := getenv(role.GoalEnv)
	if OwnJob(f, g) {
		return nil
	}
	whose := "an ad-hoc job"
	switch {
	case f.Goal != "" && f.Goal != g:
		whose = "a job of goal " + f.Goal
	case f.Goal != "":
		whose = "a job of goal " + f.Goal + " the director didn't create"
	}
	return fmt.Errorf("a goal director may %s only jobs it created (goal %q, created_by set), and job %s is %s: point one of its own jobs at it with `rotor job relate` or raise a concern instead",
		verb, g, f.ID(), whose)
}

// RelateResult says what RelateJob changed.
type RelateResult struct {
	Event events.Event
	// BlockedBy and MergesAfter are the job's fields as written.
	BlockedBy, MergesAfter []int
}

func (r RelateResult) String() string {
	return fmt.Sprintf("%s: blocked_by [%s], merges_after [%s]", r.Event.Ticket, serialList(r.BlockedBy), serialList(r.MergesAfter))
}

func serialList(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = job.FormatSerial(n)
	}
	return strings.Join(s, ", ")
}

// RelateJob adds blockedBy to job serial's blocked_by and mergesAfter to its merges_after
// (`rotor job relate`), in one job.Update logged as "relate: ...". It is the one way a goal
// director points its own job at any other (the caller checks DirectorMay with VerbEdit). Only a
// draft job, or a ready one never dispatched (job.Dispatched), may be related: a dispatched job's
// dependencies no longer hold it back. Each named job must exist and not be serial itself, and
// the result must pass job.CheckMergesAfter (no job in both fields, no cycle) and
// job.CheckNotSuperseded (no superseded job: name its replacements).
func RelateJob(data string, actor ticket.Actor, serial int, blockedBy, mergesAfter []int) (RelateResult, error) {
	if len(blockedBy) == 0 && len(mergesAfter) == 0 {
		return RelateResult{}, errors.New("name a job with --blocked-by or --merges-after")
	}
	store, err := job.Load(data)
	if err != nil {
		return RelateResult{}, err
	}
	f := store.Get(serial)
	if f == nil {
		return RelateResult{}, fmt.Errorf("no job %s", job.FormatSerial(serial))
	}
	if f.Status != ticket.Draft && f.Status != ticket.Ready {
		return RelateResult{}, fmt.Errorf("job %s is %s: only a draft job, or a ready one never dispatched, can be related", f.ID(), f.Status)
	}
	if f.Status == ticket.Ready {
		evs, err := events.Read(data)
		if err != nil {
			return RelateResult{}, err
		}
		if job.Dispatched(evs, serial) {
			return RelateResult{}, fmt.Errorf("job %s has been dispatched before: its dependencies no longer hold it back", f.ID())
		}
	}
	for _, n := range slices.Concat(blockedBy, mergesAfter) {
		if n == serial {
			return RelateResult{}, fmt.Errorf("job %s can't depend on itself", f.ID())
		}
		if store.Get(n) == nil {
			return RelateResult{}, fmt.Errorf("no job %s", job.FormatSerial(n))
		}
	}
	var parts []string
	if len(blockedBy) > 0 {
		parts = append(parts, "blocked_by +"+serialList(blockedBy))
	}
	if len(mergesAfter) > 0 {
		parts = append(parts, "merges_after +"+serialList(mergesAfter))
	}
	var res RelateResult
	moved, ev, err := job.Update(data, serial, f.Status, actor, "relate: "+strings.Join(parts, ", "), func(g *job.Job) error {
		bb, ma := union(g.BlockedBy, blockedBy), union(g.MergesAfter, mergesAfter)
		if !slices.Equal(bb, g.BlockedBy) {
			g.SetBlockedBy(bb)
		}
		if !slices.Equal(ma, g.MergesAfter) {
			g.SetMergesAfter(ma)
		}
		if err := job.CheckMergesAfter(g, store.Jobs); err != nil {
			return err
		}
		return job.CheckNotSuperseded(g, store.Jobs)
	})
	if err != nil {
		return res, err
	}
	res.Event, res.BlockedBy, res.MergesAfter = ev, moved.BlockedBy, moved.MergesAfter
	return res, nil
}

// union is have with each of add not already in it appended, in order.
func union(have, add []int) []int {
	out := slices.Clone(have)
	for _, n := range add {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}
