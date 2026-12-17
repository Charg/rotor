package merge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// Mergeability as `gh pr view --json mergeable,mergeStateStatus` reports it.
const (
	MergeableConflicting = "CONFLICTING"
	MergeableUnknown     = "UNKNOWN"
	MergeStateBehind     = "BEHIND"
	MergeStateDirty      = "DIRTY"
	MergeStateUnknown    = "UNKNOWN"
)

// Reasons for a PR round: why an open PR went back to its worker.
const (
	reasonConflict = "conflict"
	reasonReview   = "review"
)

// prRoundPrefix starts the event-log detail of every PR round, which is how prRounds counts them
// against max_pr_rounds.
const prRoundPrefix = "PR round "

// MergeRecord is what rotor remembers about an open PR's mergeability, so a restart never updates
// one head's branch twice nor sends one round's bounce twice. It lives at MergeRecordPath in the
// main checkout.
type MergeRecord struct {
	// Updated is the PR head `gh pr update-branch` last ran for.
	Updated string `json:"updated,omitempty"`
	// Round is the stay in merging (see mergingRound) Sent is for, and Reason what was sent. Sent:
	// that round's bounce message reached the worker or was saved for the next one.
	Round  int    `json:"round,omitempty"`
	Reason string `json:"reason,omitempty"`
	Sent   bool   `json:"sent,omitempty"`
	// Reviews are the IDs of the PR reviews that were sent to a worker.
	Reviews []string `json:"reviews,omitempty"`
	// Replies is the last review round's points and the posting of the worker's replies to them.
	Replies *ReplyRound `json:"replies,omitempty"`
	// WaitingOn are the jobs of the job's merges_after that weren't done when last watched
	// (trackWait): the job is held from merging while it isn't empty.
	WaitingOn []string `json:"waiting_on,omitempty"`
	// StallHead and StallState are the PR head and merge state seen since StallSince, in the stay
	// in merging StallRound (watchStall).
	StallHead  string    `json:"stall_head,omitempty"`
	StallRound int       `json:"stall_round,omitempty"`
	StallState string    `json:"stall_state,omitempty"`
	StallSince time.Time `json:"stall_since,omitzero"`
}

// MergeRecordPath is <data>/state/merge/<NNNNN>-<NN>.json.
func MergeRecordPath(data string, id ticket.ID) string {
	return filepath.Join(data, home.State, "merge", fmt.Sprintf("%05d-%02d.json", id.Job, id.Number))
}

// loadRecord reads the JSON record at path into a T; a missing file is the zero T.
func loadRecord[T any](path string) (T, error) {
	var r T
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// saveRecord writes r as JSON to path, atomically.
func saveRecord(path string, r any) error {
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

// watchOpen acts on t's open PR p, after timing how long it has sat unchanged (watchStall):
//
//   - conflicting (DIRTY / CONFLICTING): bounce the job to its worker with the conflicting
//     files and how to merge the base in (a PR round, see prBounce).
//   - UNKNOWN: nothing; GitHub is still working it out.
//   - BEHIND: `gh pr update-branch` once per head, then on to the rest.
//   - with respond_to_reviews, a review on the head not yet sent, requesting changes or only
//     commenting: bounce the job to its worker with the review (a PR round, see unsentReviews).
//     It comes before the checks so that a checks bounce, which moves the head on, never strands
//     a review.
//   - otherwise its required checks (checkPR).
func (w *Watcher) watchOpen(ctx context.Context, t subject, target Target, p pr) (string, error) {
	if err := w.watchStall(t, p); err != nil {
		return "", err
	}
	switch {
	case p.Mergeable == MergeableConflicting || p.MergeStateStatus == MergeStateDirty:
		return "", w.conflict(ctx, t, target)
	case p.Mergeable == MergeableUnknown || p.MergeStateStatus == MergeStateUnknown:
		return "", nil
	case p.MergeStateStatus == MergeStateBehind:
		if detail, err := w.updateBranch(ctx, t, p.HeadRefOid); detail != "" || err != nil {
			return detail, err
		}
	}
	if w.Config.RespondToReviews {
		if acted, err := w.unsentReviews(ctx, t, target, p.HeadRefOid); acted || err != nil {
			return "", err
		}
	}
	return w.checkPR(ctx, t, target, p.HeadRefOid)
}

// updateBranch merges the base into t's PR branch on GitHub, once per head. A failure is logged,
// not retried: a PR that stays behind is a stall for mgmt.
func (w *Watcher) updateBranch(ctx context.Context, t subject, head string) (string, error) {
	path := MergeRecordPath(w.Config.Data, t.ID)
	rec, err := loadRecord[MergeRecord](path)
	if err != nil || rec.Updated == head {
		return "", err
	}
	_, ghErr := w.GH.Run(ctx, w.Config.Root, "pr", "update-branch", t.PR)
	rec.Updated = head
	if err := saveRecord(path, rec); err != nil {
		return "", err
	}
	if ghErr != nil {
		return fmt.Sprintf("PR %s is behind its base at %s; gh pr update-branch failed: %s", t.PR, short(head), firstLine(ghErr.Error())), nil
	}
	return fmt.Sprintf("PR %s is behind its base at %s: updated its branch (gh pr update-branch)", t.PR, short(head)), nil
}

// conflict sends t back to its worker to merge the base into its branch.
func (w *Watcher) conflict(ctx context.Context, t subject, target Target) error {
	what := fmt.Sprintf("PR %s conflicts with %s", t.PR, target.Base)
	return w.prBounce(ctx, t, target, reasonConflict, StatusConflicts, what, nil, func(n, limit int) string {
		return grade.JobConflictFeedback(grade.PRConflict{
			URL: t.PR, Remote: target.Remote, Base: target.Base, Branch: t.Branch,
			Files: w.conflictFiles(ctx, target, t.Branch), Verify: w.Config.Verify, Round: n, Limit: limit,
		})
	})
}

// conflictFiles lists the files t's branch conflicts on with the base, as fetched from the remote,
// or says why it can't.
func (w *Watcher) conflictFiles(ctx context.Context, target Target, branch string) string {
	root := w.Config.Root
	if _, err := w.Git.Run(ctx, root, "fetch", "--quiet", target.Remote); err != nil {
		return "unknown (" + firstLine(err.Error()) + ")"
	}
	files, err := w.Git.Conflicts(ctx, root, "refs/heads/"+branch, "refs/remotes/"+target.Remote+"/"+target.Base)
	switch {
	case err != nil:
		return "unknown (" + firstLine(err.Error()) + ")"
	case len(files) == 0:
		return "none found locally (check the PR on GitHub)"
	}
	return strings.Join(files, ", ")
}

// prBounce is a PR round: it sends t back to in-progress with the message text builds (for round n
// of limit) sent to its worker, or saved for the next one, and forgets the PR so the next review
// pushes the fix and adopts the PR again. PR rounds don't count against max_attempts; once
// max_pr_rounds are used up the job fails instead. what names the PR and the reason, and status
// is the Status label the PR's snapshot is marked bounced with; mark, if set, notes in the record
// what was sent (the message msg), saved with it.
func (w *Watcher) prBounce(ctx context.Context, t subject, target Target, reason, status, what string,
	mark func(rec *MergeRecord, msg string), text func(n, limit int) string,
) error {
	data := w.data()
	limit := w.Config.MaxPRRounds
	used, err := prRounds(data, t.ID)
	if err != nil {
		return err
	}
	if used >= limit {
		_, err := t.move(data, ticket.Failed, fmt.Sprintf("%s after %d PR rounds (max_pr_rounds %d)", what, used, limit), change{})
		return err
	}
	n := used + 1
	round, err := mergingRound(data, t.ID)
	if err != nil {
		return err
	}
	path := MergeRecordPath(data, t.ID)
	rec, err := loadRecord[MergeRecord](path)
	if err != nil {
		return err
	}
	detail := fmt.Sprintf("%s%d/%d: %s", prRoundPrefix, n, limit, what)
	if rec.Round != round || rec.Reason != reason || !rec.Sent {
		msg := text(n, limit) + w.syncNote(ctx, t, target) + w.releasedNote(t)
		told, err := w.send(ctx, t, msg)
		if err != nil {
			return err
		}
		switch told {
		case dispatch.Gone:
			if err := ticket.SaveFeedback(data, t.ID, msg); err != nil {
				return err
			}
			detail += "; worker " + t.Worker + " is gone, feedback saved for the next worker"
		case dispatch.Queued:
			detail += "; " + dispatch.QueuedDetail(t.Worker, "feedback")
		}
		rec.Round, rec.Reason, rec.Sent = round, reason, true
		if mark != nil {
			mark(&rec, msg)
		}
		if err := saveRecord(path, rec); err != nil {
			return err
		}
	}
	if err := w.markBounced(t, status); err != nil {
		return err
	}
	noPR := ""
	_, err = t.move(data, ticket.InProgress, detail, change{PR: &noPR})
	return err
}

// syncNote tells the worker to merge the PR branch first when it has commits the local branch
// lacks (gh pr update-branch put them there): without them the next review's push is refused.
func (w *Watcher) syncNote(ctx context.Context, t subject, target Target) string {
	root := w.Config.Root
	remote := "refs/remotes/" + target.Remote + "/" + t.Branch
	if _, err := w.Git.Run(ctx, root, "fetch", "--quiet", target.Remote); err != nil {
		return ""
	}
	if _, err := w.Git.Run(ctx, root, "rev-parse", "--verify", "--quiet", remote); err != nil {
		return ""
	}
	if ok, err := w.Git.IsAncestor(ctx, root, remote, "refs/heads/"+t.Branch); err != nil || ok {
		return ""
	}
	return fmt.Sprintf("\n\nBefore anything else: %s/%s has commits %s lacks (rotor brought the PR up to date with "+
		"%s). Run `git fetch %s` and `git merge %s/%s`, or your next submit can't push.",
		target.Remote, t.Branch, t.Branch, target.Base, target.Remote, target.Remote, t.Branch)
}

// prRounds counts id's PR rounds in the event log: moves out of merging whose detail starts with
// prRoundPrefix.
func prRounds(data string, id ticket.ID) (int, error) {
	evs, err := events.Read(data)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range evs {
		if e.Ticket == id.String() && e.From == string(ticket.Merging) && e.To == string(ticket.InProgress) &&
			strings.HasPrefix(e.Detail, prRoundPrefix) {
			n++
		}
	}
	return n, nil
}
