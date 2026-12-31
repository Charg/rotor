package board

import (
	"strings"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

// PR is a job's pull request as the merge watcher last read it (merge.PRSnapshot). rotor's front
// ends never ask GitHub themselves.
type PR struct {
	// Name is "PR #33", or "PR" when the URL has no number.
	Name string
	URL  string
	// Text is its one derived status (merge.Status), "tests failed: lint", or why it was bounced,
	// "bounced: has conflicts"; "" for a PR the watcher hasn't read yet.
	Text string
	Tone Tone
	// AutoMerge is set when auto-merge is on and Text doesn't say so.
	AutoMerge bool
	// Stale is set for an open PR the watcher has stopped reading.
	Stale bool
}

// PR is f's PR; ok is false when it has none.
func (s *State) PR(f *job.Job) (PR, bool) {
	url := s.PRURL(f)
	snap, ok := s.Files.PRs[f.Serial]
	if !ok {
		return PR{Name: "PR", URL: url, Tone: ToneMuted}, url != ""
	}
	st := merge.Status(snap)
	pr := PR{Name: prName(snap), URL: url, Text: st.Text(), Tone: Tone(st.Tone), Stale: s.prStale(snap),
		AutoMerge: snap.AutoMerge && !strings.HasSuffix(st.Label, merge.AutoMergeOn)}
	if snap.Bounced != "" {
		pr.Text, pr.Tone = "bounced: "+snap.Bounced, ToneBad
	}
	return pr, true
}

// PRURL is f's PR's URL: the one recorded on it, else its snapshot's (see action.PRURL).
func (s *State) PRURL(f *job.Job) string {
	snap, ok := s.Files.PRs[f.Serial]
	return action.PRURL(f, snap, ok)
}

func (s *State) prStale(snap merge.PRSnapshot) bool {
	return snap.State == merge.StateOpen && snap.Bounced == "" && snap.Stale(s.Now)
}

func prName(snap merge.PRSnapshot) string {
	if n := snap.Number(); n != "" {
		return "PR #" + n
	}
	return "PR"
}

// prLine is f's state line when its PR is what it is about: a merging job's status, or, back in
// progress, that its PR bounced.
func (s *State) prLine(f *job.Job) (Line, bool) {
	snap, ok := s.Files.PRs[f.Serial]
	switch {
	case !ok:
	case f.Status == ticket.InProgress && snap.Bounced != "":
		return Line{Kind: LinePR, Text: "PR bounced: " + snap.Bounced, Tone: ToneBad}, true
	case f.Status == ticket.Merging && snap.Bounced == "" && (f.PR == "" || f.PR == snap.URL):
		st := merge.Status(snap)
		return Line{Kind: LinePR, Text: prName(snap) + " · " + st.Text(), Tone: Tone(st.Tone), Stale: s.prStale(snap)}, true
	}
	return Line{}, false
}

// auto is merging job f's auto-accept progress in this stay in merging, nil before the watcher's
// first pass; on is false unless f lands by auto-accept: its repo has merge_policy local,
// local_push and local_accept auto.
func (s *State) auto(f *job.Job) (a *merge.AutoLand, on bool) {
	if f.Status != ticket.Merging || !s.RepoConfig(f).AutoAccept() {
		return nil, false
	}
	if a, ok := s.Files.Autos[f.Serial]; ok && a.Round == merge.MergingRound(s.Files.Events, f.ID()) {
		return &a, true
	}
	return nil, true
}

// AutoAccept is why merging job f, under auto-accept, hasn't landed yet (merge.AutoStatus); ok is
// false for any other job.
func (s *State) AutoAccept(f *job.Job) (Line, bool) {
	a, on := s.auto(f)
	if !on {
		return Line{}, false
	}
	st := merge.AutoStatus(a)
	return Line{Kind: LineAutoAccept, Text: st.Text(), Tone: Tone(st.Tone)}, true
}

// autoHold is what an auto-accept of merging job f waits on a person for: a branch tip that isn't
// the approved commit, or a push the remote refused (each also a stall for mgmt).
func (s *State) autoHold(f *job.Job) (string, bool) {
	a, _ := s.auto(f)
	if a == nil {
		return "", false
	}
	switch a.State {
	case merge.AutoUnapproved:
		return "auto-accept held: " + a.Detail + "; send it back for grading and review, or accept it by hand", true
	case merge.AutoPushFailed:
		return "auto-accept push failed: " + a.Detail + "; fix it and accept by hand", true
	}
	return "", false
}
