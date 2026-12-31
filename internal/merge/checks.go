package merge

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Check buckets as `gh pr checks --json bucket` reports them.
const (
	BucketPass    = "pass"
	BucketFail    = "fail"
	BucketPending = "pending"
	BucketCancel  = "cancel"
)

// Log tail limits for the message a worker gets when its PR's checks fail.
const (
	logTailLines = 80
	logTailBytes = 6000
)

// prCheck is one entry of `gh pr checks --json name,bucket,link,completedAt,workflow`.
type prCheck struct {
	Name        string `json:"name"`
	Bucket      string `json:"bucket"`
	Link        string `json:"link"`
	CompletedAt string `json:"completedAt"`
	Workflow    string `json:"workflow"`
}

func (c prCheck) failed() bool { return c.Bucket == BucketFail || c.Bucket == BucketCancel }

// MaxCancelledReruns is how many times rotor reruns a head's checks that only were cancelled
// (none failed) before it stops and tells mgmt. None of them costs the worker an attempt.
const MaxCancelledReruns = 3

func (c prCheck) completed() time.Time {
	ts, _ := time.Parse(time.RFC3339, c.CompletedAt)
	return ts
}

// label is the check's name with its workflow: "test (ci)".
func (c prCheck) label() string {
	if c.Workflow == "" || c.Workflow == c.Name {
		return c.Name
	}
	return c.Name + " (" + c.Workflow + ")"
}

var runIDPattern = regexp.MustCompile(`/actions/runs/(\d+)`)

// runID is the Actions run behind the check, or "" for a check that isn't one.
func (c prCheck) runID() string {
	if m := runIDPattern.FindStringSubmatch(c.Link); m != nil {
		return m[1]
	}
	return ""
}

// ChecksRecord is what rotor remembers about a merging job's PR checks, so a restart never
// reruns a head commit's checks twice nor sends one round's bounce twice. It lives at
// ChecksRecordPath in the project's data directory.
type ChecksRecord struct {
	// Head is the PR head commit the rest is about; a record of another head counts as none.
	Head string `json:"head"`
	// Rerun: a rerun of Head's failed checks was started. Since is the latest completion among
	// the checks rerun last (failed or cancelled); a result completed no later is the old one, not
	// the rerun's.
	Rerun bool      `json:"rerun,omitempty"`
	Since time.Time `json:"since,omitzero"`
	// Failed: Head's failed checks were rerun, or found not rerunnable; the next failure bounces.
	Failed bool `json:"failed,omitempty"`
	// Cancelled counts the reruns of Head's checks started when they only were cancelled (at most
	// MaxCancelledReruns). GaveUp: they were cancelled again past that, or couldn't be rerun, and
	// rotor told mgmt (escalate.CancelledPrefix); it reruns no more of Head's cancelled checks.
	Cancelled int  `json:"cancelled,omitempty"`
	GaveUp    bool `json:"gave_up,omitempty"`
	// Round is the stay in merging (see mergingRound) Sent is for. Sent: that round's bounce message
	// reached the worker or was saved for the next one.
	Round int  `json:"round,omitempty"`
	Sent  bool `json:"sent,omitempty"`
}

// ChecksRecordPath is <data>/state/checks/<NNNNN>-<NN>.json.
func ChecksRecordPath(data string, id ticket.ID) string {
	return filepath.Join(data, home.State, "checks", fmt.Sprintf("%05d-%02d.json", id.Job, id.Number))
}

func loadChecksRecord(data string, id ticket.ID) (ChecksRecord, error) {
	return loadRecord[ChecksRecord](ChecksRecordPath(data, id))
}

func saveChecksRecord(data string, id ticket.ID, r ChecksRecord) error {
	return saveRecord(ChecksRecordPath(data, id), r)
}

// checkPR acts on the required checks of t's open PR at head:
//
//   - any pending, or none failed or cancelled, or a rerun's result not in yet, or the job waits on
//     its merges_after: nothing.
//   - failed, and head's failures not rerun yet: rerun them once, in case it was a flake, with any
//     cancelled ones beside them.
//   - failed again after the rerun (or not rerunnable): bounce the job to in-progress with the
//     failing checks and their log tail sent to the worker, counted against max_attempts; failed
//     once attempts run out.
//   - only cancelled (infrastructure, not the worker's code): rerun them, up to MaxCancelledReruns
//     times per head, none costing an attempt. Cancelled again past that, or not rerunnable: log
//     it once per head (escalate.CancelledPrefix), which tells mgmt, and leave the job in merging,
//     where its stall timer still runs.
func (w *Watcher) checkPR(ctx context.Context, t subject, target Target, head string) (string, error) {
	data := w.data()
	checks, err := w.requiredChecks(ctx, t.PR)
	if err != nil {
		return "", err
	}
	if t.snap != nil {
		t.snap.Checks = countChecks(checks)
	}
	rec, err := loadChecksRecord(data, t.ID)
	if err != nil {
		return "", err
	}
	if rec.Head != head {
		rec = ChecksRecord{Head: head}
	}
	var failed, cancelled []prCheck
	for _, c := range checks {
		switch {
		case c.Bucket == BucketPending:
			return "", nil
		case !c.failed():
		case (rec.Rerun || rec.Cancelled > 0) && !c.completed().After(rec.Since):
			// The rerun hasn't reported yet: this is the result it is rerunning.
			return "", nil
		case c.Bucket == BucketCancel:
			cancelled = append(cancelled, c)
		default:
			failed = append(failed, c)
		}
	}
	if len(failed)+len(cancelled) == 0 || len(t.waiting) > 0 {
		// Waiting on merges_after: failures are expected until those merge (trackWait reruns
		// them once the wait ends).
		return "", nil
	}
	if len(failed) == 0 {
		return w.cancelledOnly(ctx, t, rec, cancelled)
	}
	if !rec.Failed {
		rec.Failed = true
		reran, detail, err := w.rerun(ctx, t, &rec, append(failed, cancelled...))
		if err != nil {
			return "", err
		}
		if reran {
			rec.Rerun = true
			if err := saveChecksRecord(data, t.ID, rec); err != nil {
				return "", err
			}
			return fmt.Sprintf("PR checks failed on %s (%s): rerunning failed jobs once (%s)", short(head), labels(failed), detail), nil
		}
		if err := saveChecksRecord(data, t.ID, rec); err != nil {
			return "", err
		}
	}
	return "", w.bounce(ctx, t, target, failed)
}

// cancelledOnly acts on t's checks at rec.Head that were cancelled, with none failed: rerun them
// while head's budget lasts (MaxCancelledReruns), else tell mgmt once and leave the job in merging.
func (w *Watcher) cancelledOnly(ctx context.Context, t subject, rec ChecksRecord, cancelled []prCheck) (string, error) {
	data := w.data()
	if rec.GaveUp {
		return "", nil
	}
	head := rec.Head
	why := fmt.Sprintf("cancelled again after %d reruns", rec.Cancelled)
	if rec.Cancelled < MaxCancelledReruns {
		rec.Cancelled++
		reran, detail, err := w.rerun(ctx, t, &rec, cancelled)
		if err != nil {
			return "", err
		}
		if reran || len(runIDs(cancelled)) > 0 {
			// A rerun gh refused still spends a try, so a gh that keeps failing ends in mgmt's hands.
			if err := saveChecksRecord(data, t.ID, rec); err != nil {
				return "", err
			}
			return fmt.Sprintf("PR checks cancelled on %s (%s): rerunning cancelled jobs (%d/%d, %s)",
				short(head), labels(cancelled), rec.Cancelled, MaxCancelledReruns, detail), nil
		}
		why = "not rerunnable (no Actions run)"
	}
	logged, err := stallLogged(data, t.ID, escalate.CancelledMarker(t.PR, head))
	if err != nil {
		return "", err
	}
	if !logged {
		detail := escalate.CancelledDetail(t.PR, head, labels(cancelled), why)
		if _, err := t.move(data, ticket.Merging, detail, change{}); err != nil {
			return "", err
		}
	}
	rec.GaveUp = true
	return "", saveChecksRecord(data, t.ID, rec)
}

// requiredChecks reads the PR's required checks. A PR with none reported has none failing.
func (w *Watcher) requiredChecks(ctx context.Context, url string) ([]prCheck, error) {
	out, err := w.GH.Run(ctx, w.Config.Root, "pr", "checks", url, "--required", "--json", "name,bucket,link,completedAt,workflow")
	if err != nil {
		if msg := err.Error(); strings.Contains(msg, "no checks reported") || strings.Contains(msg, "no required checks reported") {
			return nil, nil
		}
		// gh exits non-zero for failing or pending checks; its JSON is still the answer.
		if len(out) == 0 || !json.Valid(out) {
			return nil, fmt.Errorf("read PR %s checks: %w", url, err)
		}
	}
	var checks []prCheck
	if err := json.Unmarshal(out, &checks); err != nil {
		return nil, fmt.Errorf("gh pr checks: %w", err)
	}
	return checks, nil
}

// rerun reruns the failed and cancelled jobs of the checks' runs and, when any started, moves
// rec.Since to the latest of the checks' completions. It reports whether any started, and a
// detail naming the runs and gh's problems with the others.
func (w *Watcher) rerun(ctx context.Context, t subject, rec *ChecksRecord, checks []prCheck) (bool, string, error) {
	var reran, problems []string
	for _, id := range runIDs(checks) {
		if _, err := w.GH.Run(ctx, w.Config.Root, "run", "rerun", id, "--failed"); err != nil {
			problems = append(problems, firstLine(err.Error()))
			continue
		}
		reran = append(reran, id)
	}
	if len(reran) > 0 {
		for _, c := range checks {
			if ts := c.completed(); ts.After(rec.Since) {
				rec.Since = ts
			}
		}
	}
	detail := "run " + strings.Join(reran, ", ")
	if len(reran) == 0 {
		detail = "no run rerun"
	}
	if len(problems) > 0 {
		detail += "; " + strings.Join(problems, "; ")
	}
	return len(reran) > 0, detail, nil
}

// bounce sends t back to in-progress with the failing checks and their log tail sent to its worker,
// or fails it once max_attempts is used up. The PR is forgotten so that the next review pushes the
// fix and adopts the PR again by its head branch.
func (w *Watcher) bounce(ctx context.Context, t subject, target Target, failed []prCheck) error {
	data := w.data()
	limit := w.Config.MaxAttempts
	if t.Attempts >= limit {
		_, err := t.move(data, ticket.Failed,
			fmt.Sprintf("PR checks failed (%s) after %d attempts (max_attempts %d): %s", labels(failed), t.Attempts, limit, t.PR), change{})
		return err
	}
	round, err := mergingRound(data, t.ID)
	if err != nil {
		return err
	}
	rec, err := loadChecksRecord(data, t.ID)
	if err != nil {
		return err
	}
	n := t.Attempts + 1
	detail := fmt.Sprintf("PR checks failed (%s), attempt %d/%d: %s", labels(failed), n, limit, t.PR)
	if rec.Round != round || !rec.Sent {
		text := grade.JobChecksFeedback(n, limit, w.checksFeedback(ctx, t.PR, failed)) + w.syncNote(ctx, t, target) + w.releasedNote(t)
		note, err := w.deliverBounce(ctx, t, text)
		if err != nil {
			return err
		}
		detail += note
		rec.Round, rec.Sent = round, true
		if err := saveChecksRecord(data, t.ID, rec); err != nil {
			return err
		}
	}
	if err := w.markBounced(t, StatusTestsFailed); err != nil {
		return err
	}
	noPR := ""
	_, err = t.move(data, ticket.InProgress, detail, change{PR: &noPR, Attempts: n})
	return err
}

// deliverBounce tells t's worker a send-back's text (send): typed or queued for a live one, saved
// as waiting feedback for the next worker when it is gone. It returns what to add to the
// transition's detail ("" when typed).
func (w *Watcher) deliverBounce(ctx context.Context, t subject, text string) (string, error) {
	told, err := w.send(ctx, t, text)
	if err != nil {
		return "", err
	}
	switch told {
	case dispatch.Parked:
		if err := ticket.SaveFeedback(w.data(), t.ID, text); err != nil {
			return "", err
		}
		return "; " + dispatch.ParkedDetail(t.goal(), "feedback"), nil
	case dispatch.Gone:
		if err := ticket.SaveFeedback(w.data(), t.ID, text); err != nil {
			return "", err
		}
		return "; worker " + t.Worker + " is gone, feedback saved for the next worker", nil
	case dispatch.Queued:
		return "; " + dispatch.QueuedDetail(t.Worker, "feedback"), nil
	}
	return "", nil
}

// checksFeedback is what the worker is told about failing checks: their names and links, then the
// tail of each failed run's log.
func (w *Watcher) checksFeedback(ctx context.Context, url string, failed []prCheck) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Required checks are failing on PR %s:\n\n", url)
	for _, c := range failed {
		fmt.Fprintf(&b, "- %s: %s\n", c.label(), c.Link)
	}
	for _, id := range runIDs(failed) {
		out, err := w.GH.Run(ctx, w.Config.Root, "run", "view", id, "--log-failed")
		if err != nil {
			fmt.Fprintf(&b, "\n(couldn't read run %s's log: %s)\n", id, firstLine(err.Error()))
			continue
		}
		fmt.Fprintf(&b, "\nTail of `gh run view %s --log-failed`:\n\n```\n%s\n```\n", id, tail(string(out)))
	}
	return b.String()
}

// send tells t's worker text (dispatch.TellJob): typed when it is idle, queued in its inbox when it
// is busy. It reports dispatch.Gone when the worker is gone, or when there is no core to reach it
// through, and dispatch.Parked, sending nothing, while the job's goal is held.
func (w *Watcher) send(ctx context.Context, t subject, text string) (dispatch.Told, error) {
	told, err := dispatch.TellJob(ctx, w.Core, w.data(), &job.Job{Serial: t.ID.Job, Worker: t.Worker, Goal: t.goal()}, text)
	if err != nil {
		return "", fmt.Errorf("send PR feedback to worker %s: %w", t.Worker, err)
	}
	return told, nil
}

// mergingRound counts id's moves into merging in the event log: one per stay in merging.
func mergingRound(data string, id ticket.ID) (int, error) {
	evs, err := events.Read(data)
	if err != nil {
		return 0, err
	}
	return MergingRound(evs, id.String()), nil
}

// MergingRound counts job id's moves into merging in evs, the event log: the number of its
// current stay in merging, as the merge watcher keys its records (the board reads them so too).
func MergingRound(evs []events.Event, id string) int {
	n := 0
	for _, e := range evs {
		if e.Ticket == id && e.To == string(ticket.Merging) && e.From != string(ticket.Merging) {
			n++
		}
	}
	return n
}

// runIDs are the distinct Actions runs behind the checks, in order.
func runIDs(checks []prCheck) []string {
	var ids []string
	for _, c := range checks {
		if id := c.runID(); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func labels(checks []prCheck) string {
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = c.label()
	}
	return strings.Join(names, ", ")
}

// tail keeps the last logTailLines lines of a log, at most logTailBytes of them, verbatim.
func tail(log string) string {
	lines := strings.Split(strings.TrimRight(log, "\n"), "\n")
	if len(lines) > logTailLines {
		lines = lines[len(lines)-logTailLines:]
	}
	s := strings.Join(lines, "\n")
	if len(s) > logTailBytes {
		s = s[len(s)-logTailBytes:]
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	return s
}
