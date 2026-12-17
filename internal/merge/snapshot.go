package merge

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// Mergeable as `gh pr view --json mergeable` reports a PR that can merge, and the review decision
// of a PR still waiting for a required review.
const (
	MergeableMergeable   = "MERGEABLE"
	ReviewReviewRequired = "REVIEW_REQUIRED"
)

// SnapshotRefresh is how old a snapshot's checked_at may get before an otherwise unchanged pass
// rewrites it. Writes under state/ trigger reconciler passes, so a snapshot is not rewritten on
// every pass: once per reconciler resync interval (reconcile.DefaultResync) is enough to tell a live
// watcher from a stopped one.
const SnapshotRefresh = time.Minute

// StaleAfter is how old a snapshot's checked_at gets before the board marks it stale: three
// reconciler intervals.
const StaleAfter = 3 * SnapshotRefresh

// PRChecks counts a PR's required checks by outcome.
type PRChecks struct {
	Pending     int      `json:"pending"`
	Passed      int      `json:"passed"`
	Failed      int      `json:"failed"`
	FailedNames []string `json:"failed_names,omitempty"`
	// Cancelled is how many of Failed were cancelled rather than failed.
	Cancelled int `json:"cancelled,omitempty"`
}

// PRSnapshot is what the merge watcher last learned about a job's PR, for the board and
// `rotor job show` (which never call gh themselves). It lives at PRSnapshotPath in the main
// checkout and is written only when it changes (see SnapshotRefresh).
type PRSnapshot struct {
	URL            string   `json:"url"`
	State          string   `json:"state"`
	Head           string   `json:"head,omitempty"`
	Base           string   `json:"base,omitempty"`
	Mergeable      string   `json:"mergeable,omitempty"`
	MergeState     string   `json:"merge_state,omitempty"`
	ReviewDecision string   `json:"review_decision,omitempty"`
	AutoMerge      bool     `json:"auto_merge,omitempty"`
	Checks         PRChecks `json:"checks"`
	// Rerun: a rerun of Head's failed checks is in flight (ChecksRecord).
	Rerun bool `json:"rerun,omitempty"`
	// CancelledReruns is how many reruns of Head's cancelled checks rotor has started
	// (ChecksRecord.Cancelled, out of MaxCancelledReruns), while it still reruns them.
	CancelledReruns int `json:"cancelled_reruns,omitempty"`
	// Bounced is why the PR sent its job back to the worker (a Status label, e.g. "has
	// conflicts"); "" while the job is still in merging. The next submit replaces the snapshot.
	Bounced string `json:"bounced,omitempty"`
	// CheckedAt is when the watcher last read the PR; ChangedAt when anything else last changed.
	CheckedAt time.Time `json:"checked_at"`
	ChangedAt time.Time `json:"changed_at"`
}

// Stale reports whether the watcher hasn't read the PR for longer than StaleAfter at now.
func (s PRSnapshot) Stale(now time.Time) bool {
	return now.Sub(s.CheckedAt) > StaleAfter
}

// Number is the PR's number from its URL ("33"), or "" if the URL isn't a PR's.
func (s PRSnapshot) Number() string {
	_, _, _, n, err := splitPR(s.URL)
	if err != nil {
		return ""
	}
	return n
}

// Summary is the snapshot in one line, as `rotor job show` prints it: the URL and its status
// ("https://github.com/o/r/pull/33 · tests failed: test"), or why it bounced, marked stale at now
// if the watcher has stopped reading an open PR.
func (s PRSnapshot) Summary(now time.Time) string {
	text := s.URL + " · " + Status(s).Text()
	if s.Bounced != "" {
		return s.URL + " · bounced: " + s.Bounced
	}
	if s.State == StateOpen && s.Stale(now) {
		text += " (stale)"
	}
	return text
}

// PRDir is where PR snapshots live, relative to the main checkout.
const PRDir = home.State + "/pr"

// PRSnapshotPath is <data>/state/pr/<NNNNN>-<NN>.json.
func PRSnapshotPath(data string, id ticket.ID) string {
	return filepath.Join(data, filepath.FromSlash(PRDir), fmt.Sprintf("%05d-%02d.json", id.Job, id.Number))
}

// LoadPRSnapshot reads id's snapshot. ok is false when there is none.
func LoadPRSnapshot(data string, id ticket.ID) (s PRSnapshot, ok bool, err error) {
	path := PRSnapshotPath(data, id)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return s, false, nil
	}
	s, err = loadRecord[PRSnapshot](path)
	return s, err == nil, err
}

// LoadPRSnapshots reads every snapshot under data's state/pr, by job serial. Unreadable ones
// are skipped: the board shows what it can.
func LoadPRSnapshots(data string) map[int]PRSnapshot {
	paths, _ := filepath.Glob(filepath.Join(data, filepath.FromSlash(PRDir), "*.json"))
	out := map[int]PRSnapshot{}
	for _, p := range paths {
		var serial, number int
		if _, err := fmt.Sscanf(filepath.Base(p), "%05d-%02d.json", &serial, &number); err != nil || number != 0 {
			continue
		}
		s, err := loadRecord[PRSnapshot](p)
		if err != nil {
			continue
		}
		out[serial] = s
	}
	return out
}

// SavePRSnapshot writes s as id's snapshot at now, atomically, unless it says what the one on disk
// says and that was checked less than SnapshotRefresh ago. ChangedAt moves only when a field other
// than CheckedAt changes. It reports whether it wrote.
func SavePRSnapshot(data string, id ticket.ID, s PRSnapshot, now time.Time) (bool, error) {
	old, ok, err := LoadPRSnapshot(data, id)
	if err != nil {
		return false, err
	}
	now = now.UTC().Truncate(time.Second)
	s.CheckedAt, s.ChangedAt = now, now
	if ok && sameSnapshot(old, s) {
		if now.Sub(old.CheckedAt) < SnapshotRefresh {
			return false, nil
		}
		s.ChangedAt = old.ChangedAt
	}
	return true, saveRecord(PRSnapshotPath(data, id), s)
}

// RemovePRSnapshot removes id's snapshot, if any: a reaped job has no PR to show.
func RemovePRSnapshot(data string, id ticket.ID) error {
	err := os.Remove(PRSnapshotPath(data, id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// sameSnapshot reports whether a and b agree on everything but their timestamps.
func sameSnapshot(a, b PRSnapshot) bool {
	a.CheckedAt, a.ChangedAt, b.CheckedAt, b.ChangedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if len(a.Checks.FailedNames) == 0 {
		a.Checks.FailedNames = nil
	}
	if len(b.Checks.FailedNames) == 0 {
		b.Checks.FailedNames = nil
	}
	return reflect.DeepEqual(a, b)
}

// Tone is how a PRStatus reads at a glance.
type Tone string

// Tones: good news, rotor or CI at work, waiting on a person, and trouble.
const (
	ToneGood    Tone = "good"
	ToneWorking Tone = "working"
	ToneWaiting Tone = "waiting"
	ToneBad     Tone = "bad"
)

// PR status labels (Status).
const (
	StatusMerged           = "merged"
	StatusClosed           = "closed"
	StatusConflicts        = "has conflicts"
	StatusTestsFailed      = "tests failed"
	StatusRerunning        = "rerunning tests"
	StatusCancelled        = "checks cancelled"
	StatusRunning          = "running tests"
	StatusBehind           = "behind base"
	StatusChangesRequested = "changes requested"
	StatusReviewComments   = "review comments"
	StatusWaitingReview    = "waiting for review"
	StatusAllGreen         = "all green"
	StatusChecking         = "checking"
)

// AutoMergeOn is the suffix of an all-green label when auto-merge is enabled.
const AutoMergeOn = " · auto-merge on"

// PRStatus is a snapshot's one derived status: Label ("tests failed"), its Tone, and Detail (the
// failed checks' names, or "").
type PRStatus struct {
	Label  string
	Tone   Tone
	Detail string
}

// Text is the label with its detail: "tests failed: test, lint".
func (p PRStatus) Text() string {
	if p.Detail == "" {
		return p.Label
	}
	return p.Label + ": " + p.Detail
}

// Status derives a PR's status from its snapshot: the first of merged, closed, has conflicts,
// tests failed (rerunning tests while a rerun is in flight), checks cancelled (rerunning (n/3)
// while rotor reruns them, see CancelledLabel), running tests, behind base, changes requested,
// waiting for review, all green, else checking.
func Status(s PRSnapshot) PRStatus {
	failed := strings.Join(s.Checks.FailedNames, ", ")
	switch {
	case s.State == StateMerged:
		return PRStatus{Label: StatusMerged, Tone: ToneGood}
	case s.State == StateClosed:
		return PRStatus{Label: StatusClosed, Tone: ToneBad}
	case s.Mergeable == MergeableConflicting || s.MergeState == MergeStateDirty:
		return PRStatus{Label: StatusConflicts, Tone: ToneBad}
	case s.Checks.Failed > 0 && s.Rerun:
		return PRStatus{Label: StatusRerunning, Tone: ToneWorking, Detail: failed}
	case s.Checks.Failed > s.Checks.Cancelled:
		return PRStatus{Label: StatusTestsFailed, Tone: ToneBad, Detail: failed}
	case s.CancelledReruns > 0 && (s.Checks.Cancelled > 0 || s.Checks.Pending > 0):
		return PRStatus{Label: CancelledLabel(s.CancelledReruns), Tone: ToneWorking, Detail: failed}
	case s.Checks.Cancelled > 0:
		return PRStatus{Label: StatusCancelled, Tone: ToneBad, Detail: failed}
	case s.Checks.Pending > 0:
		return PRStatus{Label: StatusRunning, Tone: ToneWorking}
	case s.MergeState == MergeStateBehind:
		return PRStatus{Label: StatusBehind, Tone: ToneWorking}
	case s.ReviewDecision == ReviewChangesRequested:
		return PRStatus{Label: StatusChangesRequested, Tone: ToneBad}
	case s.ReviewDecision == ReviewReviewRequired:
		return PRStatus{Label: StatusWaitingReview, Tone: ToneWaiting}
	case s.Mergeable == MergeableMergeable:
		label := StatusAllGreen
		if s.AutoMerge {
			label += AutoMergeOn
		}
		return PRStatus{Label: label, Tone: ToneGood}
	}
	return PRStatus{Label: StatusChecking, Tone: ToneWorking}
}

// Auto-accept labels (AutoStatus): what the board shows for a merging job under local_accept auto.
const (
	AutoLabelLanding    = "auto-landing"
	AutoLabelBusy       = "waiting: checkout busy"
	AutoLabelVerifying  = "verifying"
	AutoLabelRetrying   = "retrying push"
	AutoLabelPushFailed = "push failed"
	AutoLabelUnapproved = "held: unapproved commits"
)

// AutoStatus is the status of a merging job under local_accept auto, from its auto-accept progress
// (MergeRecord.Auto; nil before the watcher's first pass): auto-landing, waiting: checkout busy,
// verifying (with "ended without a verdict" when the pre-push verify was lost), retrying push, or
// push failed with the first line of git's error.
func AutoStatus(a *AutoLand) PRStatus {
	if a == nil {
		return PRStatus{Label: AutoLabelLanding, Tone: ToneWorking}
	}
	switch a.State {
	case AutoBusy:
		return PRStatus{Label: AutoLabelBusy, Tone: ToneWaiting}
	case AutoVerifying:
		if a.Verify != nil && a.Verify.State == VerifyLost {
			return PRStatus{Label: AutoLabelVerifying, Tone: ToneBad, Detail: "ended without a verdict"}
		}
		return PRStatus{Label: AutoLabelVerifying, Tone: ToneWorking}
	case AutoRetrying:
		return PRStatus{Label: AutoLabelRetrying, Tone: ToneWorking}
	case AutoPushFailed:
		return PRStatus{Label: AutoLabelPushFailed, Tone: ToneBad, Detail: firstLine(a.Detail)}
	case AutoUnapproved:
		return PRStatus{Label: AutoLabelUnapproved, Tone: ToneBad}
	}
	return PRStatus{Label: AutoLabelLanding, Tone: ToneWorking}
}

// LoadAutoLands reads the auto-accept progress (MergeRecord.Auto) of every job's merge record under
// data, by job serial: only those with one. Unreadable records are skipped: the board shows what
// it can.
func LoadAutoLands(data string) map[int]AutoLand {
	paths, _ := filepath.Glob(filepath.Join(data, home.State, "merge", "[0-9][0-9][0-9][0-9][0-9]-00.json"))
	out := map[int]AutoLand{}
	for _, p := range paths {
		rec, err := loadRecord[MergeRecord](p)
		if err != nil || rec.Auto == nil {
			continue
		}
		var serial int
		if _, err := fmt.Sscanf(filepath.Base(p), "%05d-00.json", &serial); err == nil {
			out[serial] = *rec.Auto
		}
	}
	return out
}

// CancelledLabel is the status of a PR whose cancelled checks rotor is rerunning for the n-th
// time: "checks cancelled, rerunning (n/3)".
func CancelledLabel(n int) string {
	return fmt.Sprintf("%s, rerunning (%d/%d)", StatusCancelled, n, MaxCancelledReruns)
}

// countChecks counts checks by outcome: pending, failed (failed or cancelled, Cancelled counting
// the latter) or passed (the rest).
func countChecks(checks []prCheck) PRChecks {
	var c PRChecks
	for _, ch := range checks {
		switch {
		case ch.Bucket == BucketPending:
			c.Pending++
		case ch.failed():
			c.Failed++
			if ch.Bucket == BucketCancel {
				c.Cancelled++
			}
			c.FailedNames = append(c.FailedNames, ch.Name)
		default:
			c.Passed++
		}
	}
	return c
}
