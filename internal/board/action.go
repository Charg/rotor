package board

import (
	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Action is something a person can do with a job, by name: a front end gives it its key or button.
// Each is an internal/action function or rotor job command, except where said.
type Action string

// Actions.
const (
	ActionReady      Action = "ready"
	ActionPark       Action = "park"
	ActionAnswer     Action = "answer"
	ActionTell       Action = "tell"
	ActionFocus      Action = "focus"      // show the worker's terminal
	ActionBrainstorm Action = "brainstorm" // rotor job shape: a shaping or triage session
	ActionCloseAll   Action = "close-all"  // close every open proposal of a spike with one note
	ActionLog        Action = "log"
	ActionFail       Action = "fail"
	ActionRetry      Action = "retry"
	ActionWaive      Action = "waive"
	ActionMerge      Action = "merge"
	// ActionRebuildPreview and ActionRedeliverPreview are rotor preview and rotor preview deliver.
	ActionRebuildPreview   Action = "rebuild-preview"
	ActionRedeliverPreview Action = "redeliver-preview"
	ActionOpenPR           Action = "open-pr"
	ActionTracker          Action = "tracker" // open the job's tracker refs
	ActionReap             Action = "reap"
	ActionReport           Action = "report" // open the spike's report, or the review's
)

// AllActions are the actions in the order Actions offers them.
var AllActions = []Action{
	ActionReady, ActionPark, ActionAnswer, ActionTell, ActionFocus, ActionBrainstorm, ActionCloseAll, ActionLog,
	ActionFail, ActionRetry, ActionWaive, ActionMerge, ActionRebuildPreview, ActionRedeliverPreview, ActionOpenPR,
	ActionTracker, ActionReap, ActionReport,
}

// Actions are the actions that apply to f now, in AllActions' order. The internal/action functions
// decide again when one is taken.
func (s *State) Actions(f *job.Job) []Action {
	var out []Action
	for _, a := range AllActions {
		if s.applies(a, f) {
			out = append(out, a)
		}
	}
	return out
}

func (s *State) applies(a Action, f *job.Job) bool {
	allowed := func(to ticket.Status) bool { return job.Check(f.Kind, f.Status, to, ticket.Human) == nil }
	switch a {
	case ActionReady:
		return f.Status == ticket.Draft && allowed(ticket.Ready)
	case ActionPark:
		// Ready, or failed without ever having been dispatched.
		return allowed(ticket.Draft) && (f.Status != ticket.Failed || !job.Dispatched(s.Files.Events, f.Serial))
	case ActionAnswer:
		return f.Status == ticket.NeedsInput
	case ActionTell:
		return f.Status == ticket.InProgress
	case ActionFocus:
		_, ok := s.Worker(f)
		return ok || f.Worker != ""
	case ActionBrainstorm:
		return action.ShapeableWith(f, s.OpenProposals(f)) == nil
	case ActionCloseAll:
		return len(s.OpenProposals(f)) > 0
	case ActionLog:
		return true
	case ActionFail:
		return allowed(ticket.Failed)
	case ActionRetry:
		return f.Status == ticket.Failed
	case ActionWaive:
		return s.Waivable(f)
	case ActionMerge:
		return f.Status == ticket.Merging
	case ActionRebuildPreview, ActionRedeliverPreview:
		return s.PreviewOn(f)
	case ActionOpenPR:
		return s.PRURL(f) != ""
	case ActionTracker:
		return len(f.TrackerRefs()) > 0
	case ActionReap:
		return s.leftover(f)
	case ActionReport:
		_, spike := s.Report(f)
		_, review := s.ReviewReport(f)
		return spike || review
	}
	return false
}
