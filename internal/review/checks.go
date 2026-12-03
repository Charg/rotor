package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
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

// ChecksRecord is what rotor remembers about a review ticket's PR checks, so a restart never
// reruns a head commit's checks twice nor sends one round's bounce twice. It lives at
// ChecksRecordPath in the main checkout.
type ChecksRecord struct {
	// Head is the PR head commit whose failed checks were rerun (or found not rerunnable).
	Head string `json:"head"`
	// Rerun: a rerun was started for Head. Since is the latest completion among the checks that
	// had failed then; a failure completed no later is the old result, not the rerun's.
	Rerun bool      `json:"rerun,omitempty"`
	Since time.Time `json:"since,omitzero"`
	// Round is the stay in review (see reviewRound) Sent is for. Sent: that round's bounce message
	// reached the worker or was saved for the next one.
	Round int  `json:"round,omitempty"`
	Sent  bool `json:"sent,omitempty"`
}

// ChecksRecordPath is <root>/.rotor/checks/<NNNNN>-<NN>.json.
func ChecksRecordPath(root string, id ticket.ID) string {
	return filepath.Join(root, ticket.RotorDir, "checks", fmt.Sprintf("%05d-%02d.json", id.Feature, id.Number))
}

func loadChecksRecord(root string, id ticket.ID) (ChecksRecord, error) {
	var r ChecksRecord
	b, err := os.ReadFile(ChecksRecordPath(root, id))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("%s: %w", ChecksRecordPath(root, id), err)
	}
	return r, nil
}

func saveChecksRecord(root string, id ticket.ID, r ChecksRecord) error {
	path := ChecksRecordPath(root, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// checkPR acts on the required checks of t's open PR at head:
//
//   - any pending, or none failed: nothing.
//   - failed, and head's failed jobs not rerun yet: rerun them once, in case it was a flake.
//   - failed again after the rerun (or not rerunnable): bounce the ticket to in-progress with the
//     failing checks and their log tail sent to the worker, counted against max_attempts; failed
//     once attempts run out.
func (w *Watcher) checkPR(ctx context.Context, t *ticket.Ticket, head string) (string, error) {
	root := w.Config.Root
	checks, err := w.requiredChecks(ctx, t.PR)
	if err != nil {
		return "", err
	}
	rec, err := loadChecksRecord(root, t.ID)
	if err != nil {
		return "", err
	}
	var failed []prCheck
	for _, c := range checks {
		switch {
		case c.Bucket == BucketPending:
			return "", nil
		case !c.failed():
		case rec.Head == head && rec.Rerun && !c.completed().After(rec.Since):
			// The rerun hasn't reported yet: this is the failure it is rerunning.
			return "", nil
		default:
			failed = append(failed, c)
		}
	}
	if len(failed) == 0 {
		return "", nil
	}
	if rec.Head != head {
		detail, err := w.rerun(ctx, t, head, failed)
		if detail != "" || err != nil {
			return detail, err
		}
	}
	return "", w.bounce(ctx, t, failed)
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

// rerun reruns the failed jobs of the failed checks' runs and records that it did, for head. It
// returns "" when nothing could be rerun: the caller bounces the ticket straight away.
func (w *Watcher) rerun(ctx context.Context, t *ticket.Ticket, head string, failed []prCheck) (string, error) {
	rec := ChecksRecord{Head: head}
	var reran, problems []string
	for _, id := range runIDs(failed) {
		if _, err := w.GH.Run(ctx, w.Config.Root, "run", "rerun", id, "--failed"); err != nil {
			problems = append(problems, firstLine(err.Error()))
			continue
		}
		reran = append(reran, id)
	}
	if len(reran) > 0 {
		rec.Rerun = true
		for _, c := range failed {
			if ts := c.completed(); ts.After(rec.Since) {
				rec.Since = ts
			}
		}
	}
	if err := saveChecksRecord(w.Config.Root, t.ID, rec); err != nil {
		return "", err
	}
	if len(reran) == 0 {
		return "", nil
	}
	detail := fmt.Sprintf("PR checks failed on %s (%s): rerunning failed jobs once (run %s)",
		short(head), labels(failed), strings.Join(reran, ", "))
	if len(problems) > 0 {
		detail += "; " + strings.Join(problems, "; ")
	}
	return detail, nil
}

// bounce sends t back to in-progress with the failing checks and their log tail sent to its worker,
// or fails it once max_attempts is used up. The PR is forgotten so that the next review pushes the
// fix and adopts the PR again by its head branch.
func (w *Watcher) bounce(ctx context.Context, t *ticket.Ticket, failed []prCheck) error {
	root := w.Config.Root
	req := ticket.Request{ID: t.ID, From: ticket.Review, Actor: ticket.Rotor}
	limit := w.Config.MaxAttempts
	if t.Attempts >= limit {
		req.To = ticket.Failed
		req.Detail = fmt.Sprintf("PR checks failed (%s) after %d attempts (max_attempts %d): %s", labels(failed), t.Attempts, limit, t.PR)
		_, _, err := ticket.Transition(root, req)
		return err
	}
	round, err := reviewRound(root, t.ID)
	if err != nil {
		return err
	}
	rec, err := loadChecksRecord(root, t.ID)
	if err != nil {
		return err
	}
	n := t.Attempts + 1
	req.To = ticket.InProgress
	req.Detail = fmt.Sprintf("PR checks failed (%s), attempt %d/%d: %s", labels(failed), n, limit, t.PR)
	if rec.Round != round || !rec.Sent {
		text := grade.Feedback(n, limit, w.checksFeedback(ctx, t.PR, failed))
		sent, err := w.send(ctx, t, text)
		if err != nil {
			return err
		}
		if !sent {
			if err := ticket.SaveFeedback(root, t.ID, text); err != nil {
				return err
			}
			req.Detail += "; worker " + t.Worker + " is gone, feedback saved for the next worker"
		}
		rec.Round, rec.Sent = round, true
		if err := saveChecksRecord(root, t.ID, rec); err != nil {
			return err
		}
	}
	req.Edit = func(tk *ticket.Ticket) error {
		tk.SetAttempts(n)
		tk.SetPR("")
		return nil
	}
	_, _, err = ticket.Transition(root, req)
	return err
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

// send types text into t's worker. It reports false when the worker is gone, or when there is no
// core to reach it through; a busy worker is an error, so the next pass tries again.
func (w *Watcher) send(ctx context.Context, t *ticket.Ticket, text string) (bool, error) {
	if t.Worker == "" || w.Core == nil {
		return false, nil
	}
	r, err := hc.SendWhenReady(ctx, w.Core, hc.SendParams{Terminal: t.Worker, Text: text})
	switch {
	case err != nil:
		return false, fmt.Errorf("send failing checks to worker %s: %w", t.Worker, err)
	case r.Outcome == hc.SendBusy:
		return false, fmt.Errorf("send failing checks to worker %s: it is %s", t.Worker, r)
	}
	return r.Outcome == hc.SendDelivered, nil
}

// reviewRound counts id's moves into review in the event log: one per stay in review.
func reviewRound(root string, id ticket.ID) (int, error) {
	evs, err := events.Read(root)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range evs {
		if e.Ticket == id.String() && e.To == string(ticket.Review) && e.From != string(ticket.Review) {
			n++
		}
	}
	return n, nil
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
