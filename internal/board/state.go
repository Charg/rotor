package board

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// State is what a front end knows about a project at one moment. Its methods are the board's
// decisions about each job, made from these fields alone.
type State struct {
	Files Files
	// Config is the project's config: a job's own repo's comes from RepoConfig.
	Config config.Config
	// Mirror holds the project's core terminals, empty when CoreUp is false.
	Mirror hc.Mirror
	// CoreUp is whether the core answers: without it a missing worker says nothing.
	CoreUp bool
	Now    time.Time
	// Pass is the front end's own last reconciler pass, nil when it doesn't host the reconciler;
	// the decision then comes from the record in Files (Decision).
	Pass *reconcile.Pass
}

// Tone is how a piece of text reads at a glance; a front end picks the colour.
type Tone string

// Tones.
const (
	// ToneGood: done, or nothing left to do.
	ToneGood Tone = "good"
	// ToneWorking: rotor, an agent or CI is at work.
	ToneWorking Tone = "working"
	// ToneWaiting: held back, or a PR waiting on a person.
	ToneWaiting Tone = "waiting"
	// ToneWarn: a person should look: a question, a blocker, changes requested.
	ToneWarn Tone = "warn"
	// ToneBad: a failure.
	ToneBad Tone = "bad"
	// ToneMuted: background.
	ToneMuted Tone = "muted"
)

// Job is the job with serial n, nil when there is none: the getter for job.Resolved.
func (s *State) Job(n int) *job.Job { return s.Files.Jobs[n] }

// Jobs are the project's jobs by serial, without the concern inbox (see OpenConcerns).
func (s *State) Jobs() []*job.Job {
	out := slices.DeleteFunc(slices.Collect(maps.Values(s.Files.Jobs)), job.IsInbox)
	slices.SortFunc(out, func(a, b *job.Job) int { return cmp.Compare(a.Serial, b.Serial) })
	return out
}

// OpenConcerns are the concern inbox's open concerns.
func (s *State) OpenConcerns() []*ticket.Ticket {
	var out []*ticket.Ticket
	for _, f := range s.Files.Jobs {
		if !job.IsInbox(f) {
			continue
		}
		for _, t := range f.Tickets {
			if t.Status != ticket.Done {
				out = append(out, t)
			}
		}
		break
	}
	return out
}

// RepoConfig is the config of job f's repo (config.Config.ForRepo): its reviewers and limits. A
// job naming a repo the project doesn't have gets the project's config.
func (s *State) RepoConfig(f *job.Job) config.Config {
	if rc, err := s.Config.ForRepo(f.Repo); err == nil {
		return rc
	}
	return s.Config
}

// Active reports whether a job in status st should have an agent running.
func Active(st ticket.Status) bool {
	return st == ticket.InProgress || st == ticket.NeedsInput || st == ticket.Grading || st == ticket.Review
}

// Blockers are the jobs in f's blocked_by that aren't resolved (a missing one counts).
func (s *State) Blockers(f *job.Job) []int { return s.unresolved(f.BlockedBy) }

// MergeWaiting are the jobs in a merging f's merges_after that aren't resolved (a missing one
// counts), which hold it from merging (merge.WaitingOn); nil for a job not in merging.
func (s *State) MergeWaiting(f *job.Job) []int {
	if f.Status != ticket.Merging {
		return nil
	}
	return s.unresolved(f.MergesAfter)
}

func (s *State) unresolved(serials []int) []int {
	var out []int
	for _, n := range serials {
		if !job.Resolved(n, s.Job) {
			out = append(out, n)
		}
	}
	return out
}

// PreviewOn reports whether f is a merging job of a repo with [preview] on.
func (s *State) PreviewOn(f *job.Job) bool {
	rc, err := s.Config.ForRepo(f.Repo)
	return err == nil && rc.Preview.Enabled() && f.Status == ticket.Merging
}

// OpenProposals are done spike f's open proposals; none for any other job.
func (s *State) OpenProposals(f *job.Job) []*proposal.Proposal {
	if !action.Triage(f) {
		return nil
	}
	return proposal.OpenOf(s.Files.Proposals[f.Serial])
}

// Report is done job f's report (a spike's report.md), if it has one.
func (s *State) Report(f *job.Job) (Report, bool) {
	if _, err := action.ReportPath(f); err != nil {
		return Report{}, false
	}
	r, ok := s.Files.Reports[f.Serial]
	return r, ok
}

// Conclusion is done spike f's report's ## Conclusion on one line, "" when it has none.
func (s *State) Conclusion(f *job.Job) string {
	r, _ := s.Report(f)
	return strings.Join(strings.Fields(r.Conclusion), " ")
}

// Worker finds f's worker terminal: one labelled with the job that isn't a grader, else the
// terminal at f.Worker. Among several it prefers f.Worker, then a live one, then the newest.
func (s *State) Worker(f *job.Job) (hc.Terminal, bool) {
	id := f.ID()
	return s.terminal(func(term hc.Terminal) bool {
		return term.Job() == id && !term.Judges() && !term.Shapes()
	}, f.Worker)
}

// Shaper is job f's live shaping session (rotor job shape), if it has one.
func (s *State) Shaper(f *job.Job) (hc.Terminal, bool) {
	id := f.ID()
	var out hc.Terminal
	found := false
	for _, t := range s.Mirror.Terminals {
		if t.Shapes() && t.Job() == id && t.Live() && (!found || t.Address < out.Address) {
			out, found = t, true
		}
	}
	return out, found
}

// Graders are the graders of f, one per thing they judge (grade.Subjects: each ticket, or the
// whole job): for each, one running or finished but not yet removed.
func (s *State) Graders(f *job.Job) []hc.Terminal {
	var out []hc.Terminal
	for _, subject := range grade.Subjects(f) {
		id := subject.String()
		if g, ok := s.terminal(func(term hc.Terminal) bool {
			return term.Label(hc.LabelGrades) == id && term.Label(hc.LabelRole) == hc.RoleGrader
		}, ""); ok {
			out = append(out, g)
		}
	}
	return out
}

// terminal picks among the terminals that match: the one at addr, then a live one, then the
// newest. With none matching it falls back to the terminal at addr, if that isn't a grader.
func (s *State) terminal(match func(hc.Terminal) bool, addr string) (hc.Terminal, bool) {
	var cands []hc.Terminal
	for _, term := range s.Mirror.Terminals {
		if match(term) {
			cands = append(cands, term)
		}
	}
	if len(cands) == 0 && addr != "" {
		if term, ok := s.Mirror.Terminals[addr]; ok && !term.Judges() {
			return term, true
		}
	}
	if len(cands) == 0 {
		return hc.Terminal{}, false
	}
	rank := func(term hc.Terminal) int {
		r := 0
		if addr != "" && term.Address == addr {
			r += 2
		}
		if term.Live() {
			r++
		}
		return r
	}
	return slices.MaxFunc(cands, func(a, b hc.Terminal) int {
		return cmp.Or(rank(a)-rank(b), cmp.Compare(a.CreatedMS, b.CreatedMS), strings.Compare(a.Address, b.Address))
	}), true
}
