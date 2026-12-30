package board

import (
	"fmt"
	"slices"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// Callout is what a job waits on a person for.
type Callout struct {
	Text string
	// On is the ticket a question was asked on, zero for one on the job itself and for every other
	// callout.
	On ticket.ID
	// Actions are the actions that settle it: those of the job's Actions, in their order.
	Actions []Action
}

// Callout is what f waits on a person for, the first of: an open question, a failure at review, any
// other failure, a leftover worker to reap, a failed job it merges after, an auto-accept held on an
// unapproved tip or a refused push, a done spike's open proposals to triage, its PR's bounce, and a
// PR waiting for review or a merge. A reviewer that failed in a round is no callout.
func (s *State) Callout(f *job.Job) (Callout, bool) {
	call := func(text string, want ...Action) (Callout, bool) {
		return Callout{Text: text, Actions: slices.DeleteFunc(s.Actions(f), func(a Action) bool { return !slices.Contains(want, a) })}, true
	}
	if q, on := f.Question(); q != "" {
		c, _ := call(q, ActionAnswer, ActionOpenPR, ActionFocus)
		if on != nil {
			c.On = on.ID
		}
		return c, true
	}
	if s.FailedAtReview(f) {
		return call(s.reviewFailure(f), ActionWaive, ActionRetry, ActionReport)
	}
	if f.Status == ticket.Failed {
		return call(s.failure(f), ActionRetry, ActionLog)
	}
	if w, ok := s.Held(f); ok && w.Kind == reconcile.WaitLeftover {
		return call(w.Text, ActionReap, ActionLog)
	}
	waiting := s.MergeWaiting(f)
	for _, n := range waiting {
		if d := s.Job(n); d != nil && d.Status == ticket.Failed {
			return call(fmt.Sprintf("merges after %s %s, which failed: retry it, or drop it from this job's merges_after",
				d.ID(), d.Title()), ActionOpenPR, ActionLog)
		}
	}
	if text, ok := s.autoHold(f); ok {
		return call(text, ActionMerge, ActionLog)
	}
	if open := s.OpenProposals(f); len(open) > 0 {
		text := ProposalsText(len(open)) + " to triage"
		if c := s.Conclusion(f); c != "" {
			text += ": " + c
		}
		return call(text, ActionBrainstorm, ActionCloseAll, ActionReport)
	}
	snap, ok := s.Files.PRs[f.Serial]
	switch {
	case !ok:
	case len(waiting) > 0:
		// Held until the jobs it merges after are done: nothing to merge yet.
	case snap.Bounced != "" && f.Status == ticket.InProgress:
		return call(prName(snap)+" bounced: "+snap.Bounced, ActionFocus, ActionOpenPR)
	case f.Status == ticket.Merging && snap.State == merge.StateOpen:
		switch st := merge.Status(snap); {
		case st.Tone == merge.ToneWaiting:
			return call(prName(snap)+" is "+st.Text(), ActionOpenPR, ActionMerge)
		case st.Tone == merge.ToneGood && !snap.AutoMerge:
			return call(prName(snap)+" is all green and waits for a merge", ActionMerge, ActionOpenPR)
		}
	}
	return Callout{}, false
}

// failure is why job f failed, from its last move into failed.
func (s *State) failure(f *job.Job) string {
	for _, e := range slices.Backward(action.Log(s.Files.Events, ticket.JobID(f.Serial))) {
		if e.To != string(ticket.Failed) {
			continue
		}
		if e.Detail != "" {
			return "failed: " + e.Detail
		}
		break
	}
	return "failed"
}

// ProposalsText is "1 proposal" or "<n> proposals".
func ProposalsText(n int) string {
	if n == 1 {
		return "1 proposal"
	}
	return fmt.Sprintf("%d proposals", n)
}
