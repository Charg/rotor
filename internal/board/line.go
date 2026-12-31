package board

import (
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// Line is the one state a job shows: a short phrase and how it reads.
type Line struct {
	// Kind says what the line is about, for a front end that marks or draws some differently.
	Kind LineKind
	Text string
	Tone Tone
	// Refs are the jobs Text names, in its order.
	Refs []ticket.ID
	// Note qualifies Text: "round 1/2" after changes requested.
	Note string
	// Wait is why one of a review round's agents hasn't started, beside Text.
	Wait string
	// Stale is set when what Text says hasn't been checked for a while.
	Stale bool
}

// LineKind is what a Line is about.
type LineKind string

// Line kinds, in the order (*State).Line looks for them.
const (
	LineFailed     LineKind = "failed"
	LineSuperseded LineKind = "superseded"
	LineHeld       LineKind = "held"
	LineBlocked    LineKind = "blocked"
	// LineMergeWaiting: a merging job waiting on its merges_after.
	LineMergeWaiting LineKind = "merge-waiting"
	LineNeedsInput   LineKind = "needs-input"
	LineAutoAccept   LineKind = "auto-accept"
	LinePR           LineKind = "pr"
	LineReviewing    LineKind = "reviewing"
	LineJudging      LineKind = "judging"
	LineSentBack     LineKind = "sent-back"
	LineGrading      LineKind = "grading"
	LineWorker       LineKind = "worker"
	LineNoWorker     LineKind = "no-worker"
	LineConclusion   LineKind = "conclusion"
)

// String is the whole line as plain text: "judging · no free slot in 1..2", "changes requested
// (round 1/2)", "held: touches overlap 00001 (stale)".
func (l Line) String() string {
	out := l.Text
	if l.Note != "" {
		out += " (" + l.Note + ")"
	}
	if l.Wait != "" {
		out += " · " + l.Wait
	}
	if l.Stale {
		out += " (stale)"
	}
	return out
}

// Line is f's state: that it failed or what superseded it, its hold, its blockers, the jobs it waits
// on to merge, that it needs input, its auto-accept's or PR's status, its review's, its graders',
// else its worker's; for a done spike, its conclusion. It is the zero Line for a job with nothing
// to say beside its status.
func (s *State) Line(f *job.Job) Line {
	switch f.Status {
	case ticket.Failed:
		return Line{Kind: LineFailed, Text: "failed", Tone: ToneBad}
	case ticket.Superseded:
		return Line{Kind: LineSuperseded, Text: "superseded by " + job.SerialsText(f.SupersededBy), Tone: ToneMuted, Refs: jobIDs(f.SupersededBy)}
	}
	if h, ok := s.Held(f); ok {
		l := Line{Kind: LineHeld, Text: "held: " + h.Text, Tone: ToneWaiting, Stale: h.Stale}
		if h.Kind == reconcile.WaitOverlap {
			l.Refs = h.On
		}
		return l
	}
	if b := s.Blockers(f); len(b) > 0 {
		return Line{Kind: LineBlocked, Text: "blocked by " + serials(b), Tone: ToneWarn, Refs: jobIDs(b)}
	}
	if w := s.MergeWaiting(f); len(w) > 0 {
		return Line{Kind: LineMergeWaiting, Text: "waiting on " + serials(w), Tone: ToneWorking, Refs: jobIDs(w)}
	}
	worker, hasWorker := s.Worker(f)
	if f.Status == ticket.NeedsInput || hasWorker && worker.LiveState().Phase == hc.PhaseBlocked {
		return Line{Kind: LineNeedsInput, Text: "needs input", Tone: ToneWarn}
	}
	if l, ok := s.AutoAccept(f); ok {
		return l
	}
	if l, ok := s.prLine(f); ok {
		return l
	}
	if l, ok := s.Review(f); ok {
		return l
	}
	if f.Status == ticket.Grading {
		if gs := s.Graders(f); len(gs) > 0 {
			return Line{Kind: LineGrading, Text: "graders " + phasesText(gs), Tone: ToneWorking}
		}
	}
	if hasWorker {
		ls := worker.LiveState()
		return Line{Kind: LineWorker, Text: ls.String(), Tone: phaseTone(ls.Phase)}
	}
	if Active(f.Status) && s.CoreUp {
		return Line{Kind: LineNoWorker, Text: "no worker", Tone: ToneBad}
	}
	if c := s.Conclusion(f); c != "" {
		return Line{Kind: LineConclusion, Text: c, Tone: ToneMuted}
	}
	return Line{}
}

// phaseTone is how an agent in phase p reads.
func phaseTone(p hc.Phase) Tone {
	switch p {
	case hc.PhaseBooting:
		return ToneMuted
	case hc.PhaseWorking:
		return ToneWorking
	case hc.PhaseIdle:
		return ToneGood
	case hc.PhaseBlocked:
		return ToneWarn
	}
	return ToneBad
}

// PhaseCount is how many terminals are in a phase.
type PhaseCount struct {
	Phase hc.Phase
	N     int
}

// Phases counts terminals by phase, the ones at work first, leaving out phases none is in.
func Phases(terms []hc.Terminal) []PhaseCount {
	n := map[hc.Phase]int{}
	for _, t := range terms {
		n[t.LiveState().Phase]++
	}
	var out []PhaseCount
	for _, p := range []hc.Phase{hc.PhaseWorking, hc.PhaseBooting, hc.PhaseBlocked, hc.PhaseIdle, hc.PhaseError, hc.PhaseExited, hc.PhaseUnknown} {
		if n[p] > 0 {
			out = append(out, PhaseCount{p, n[p]})
		}
	}
	return out
}

// String is "2 working".
func (c PhaseCount) String() string { return fmt.Sprintf("%d %s", c.N, c.Phase) }

func phasesText(terms []hc.Terminal) string {
	var out []string
	for _, c := range Phases(terms) {
		out = append(out, c.String())
	}
	return strings.Join(out, " ")
}

func serials(ns []int) string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = job.FormatSerial(n)
	}
	return strings.Join(out, " ")
}

func jobIDs(ns []int) []ticket.ID {
	out := make([]ticket.ID, len(ns))
	for i, n := range ns {
		out[i] = ticket.JobID(n)
	}
	return out
}
