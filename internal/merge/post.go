package merge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/grade"
)

// replyMutation answers an inline review thread.
const replyMutation = `mutation($thread: ID!, $body: String!) {
  addPullRequestReviewThreadReply(input: {pullRequestReviewThreadId: $thread, body: $body}) {
    comment { id }
  }
}`

// A failure to post a review round's replies is retried after postRetryBase, doubling each time up
// to postRetryMax, and the rest are given up (a deleted thread, a locked conversation) once posting
// has failed for postGiveUpAfter. Retrying on time, not passes: a failure's own writes wake the
// next pass at once. Rotor never stops watching the PR for them.
const (
	postRetryBase   = time.Minute
	postRetryMax    = 15 * time.Minute
	postGiveUpAfter = time.Hour
)

// postNote runs postReplies and says what it did for the event log, a failure included (one line per
// failed attempt; passes waiting for the retry say nothing): the PR is watched (poll) whether or not
// the replies went up.
func (w *Watcher) postNote(ctx context.Context, t subject) string {
	detail, err := w.postReplies(ctx, t)
	if err != nil {
		return "PR review replies not posted yet: " + firstLine(err.Error())
	}
	return detail
}

// postReplies posts the worker's replies to t's last review PR round once the job is back in
// merging with its PR (t.PR): each inline-thread reply on its thread, the replies to review bodies
// in one PR comment, each under @<author>; then it asks each reviewer who requested changes to
// review again. Each posted key is recorded as it goes, so a restart posts only what is left, and
// the round is marked done and the replies file removed at the end. It says what it did for the
// event log, "" when nothing was pending or the next try isn't due. A failure to post is an error,
// retried after a backoff (ReplyRound.NextTry); once posting has failed for postGiveUpAfter the rest
// of the replies are given up with a note, and review is still re-requested. A failure to
// re-request review is a note in the detail.
func (w *Watcher) postReplies(ctx context.Context, t subject) (string, error) {
	data := w.data()
	root := w.Config.Root
	rec, pending, err := pendingReplies(data, t.ID)
	if err != nil || !pending || t.PR == "" {
		return "", err
	}
	round, err := mergingRound(data, t.ID)
	if err != nil || round <= rec.Replies.Round {
		return "", err
	}
	path := MergeRecordPath(data, t.ID)
	rr := rec.Replies
	now := w.now()
	if now.Before(rr.NextTry) {
		return "", nil
	}
	save := func() error { return saveRecord(path, rec) }
	replies, err := loadReplies(data, t.ID.Job, *rr)
	if err != nil {
		// Nothing rotor can post, and waiting won't change it.
		rr.Done = true
		if err := save(); err != nil {
			return "", err
		}
		return "PR review replies not posted: " + err.Error(), nil
	}
	var notes []string
	if err := w.post(ctx, t, rr, replies, save); err != nil {
		if rr.Failures == 0 {
			rr.FailingSince = now
		}
		rr.Failures++
		if now.Sub(rr.FailingSince) < postGiveUpAfter {
			rr.NextTry = now.Add(min(postRetryBase<<min(rr.Failures-1, 8), postRetryMax))
			return "", errors.Join(err, save())
		}
		notes = append(notes, fmt.Sprintf("gave up posting the rest after %d failures over %s (%d of %d posted): %s",
			rr.Failures, now.Sub(rr.FailingSince).Round(time.Minute), len(rr.Posted), len(rr.Points), firstLine(err.Error())))
	}
	var asked []string
	for _, login := range rr.Rerequest {
		if _, err := w.GH.Run(ctx, root, "pr", "edit", t.PR, "--add-reviewer", login); err != nil {
			notes = append(notes, fmt.Sprintf("couldn't ask @%s to review again: %s", login, firstLine(err.Error())))
			continue
		}
		asked = append(asked, "@"+login)
	}
	rr.Done = true
	if err := save(); err != nil {
		return "", err
	}
	if err := os.Remove(RepliesPath(data, t.ID.Job)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return repliesDetail(t.PR, replies, rr.Posted, asked, notes), nil
}

// post posts rr's replies not yet posted (see postReplies), saving rr after each.
func (w *Watcher) post(ctx context.Context, t subject, rr *ReplyRound, replies []Reply, save func() error) error {
	root := w.Config.Root
	host, _, _, _, err := splitPR(t.PR)
	if err != nil {
		return err
	}
	point := func(key string) ReplyPoint {
		i := slices.IndexFunc(rr.Points, func(p ReplyPoint) bool { return p.Key == key })
		return rr.Points[i]
	}
	var bodies []Reply
	for _, r := range replies {
		if slices.Contains(rr.Posted, r.Key) {
			continue
		}
		if !point(r.Key).Thread {
			bodies = append(bodies, r)
			continue
		}
		// gh api goes to github.com unless told the host. -f keeps the reply a string.
		if _, err := w.GH.Run(ctx, root, "api", "graphql", "--hostname", host, "-f", "query="+replyMutation,
			"-f", "thread="+r.Key, "-f", "body="+r.Reply); err != nil {
			return fmt.Errorf("reply on review thread %s of PR %s: %w", r.Key, t.PR, err)
		}
		rr.Posted = append(rr.Posted, r.Key)
		if err := save(); err != nil {
			return err
		}
	}
	if len(bodies) > 0 {
		parts := make([]string, len(bodies))
		for i, r := range bodies {
			parts[i] = fmt.Sprintf("@%s %s", point(r.Key).Author, strings.TrimSpace(r.Reply))
		}
		if _, err := w.GH.Run(ctx, root, "pr", "comment", t.PR, "--body", strings.Join(parts, "\n\n")); err != nil {
			return fmt.Errorf("reply to the reviews of PR %s: %w", t.PR, err)
		}
		for _, r := range bodies {
			rr.Posted = append(rr.Posted, r.Key)
		}
		if err := save(); err != nil {
			return err
		}
	}
	return nil
}

// repliesDetail is the event-log line for the replies posted on prURL (those of replies whose key
// is in posted): how many, by verdict, who was asked to review again, then notes.
func repliesDetail(prURL string, replies []Reply, posted, asked, notes []string) string {
	count := map[string]int{}
	n := 0
	for _, r := range replies {
		if slices.Contains(posted, r.Key) {
			count[r.Verdict]++
			n++
		}
	}
	var verdicts []string
	for _, v := range []string{grade.VerdictFixed, grade.VerdictDeclined, grade.VerdictAsked} {
		if count[v] > 0 {
			verdicts = append(verdicts, fmt.Sprintf("%d %s", count[v], v))
		}
	}
	detail := fmt.Sprintf("posted %d repl%s to the review of PR %s", n, pluralY(n), prURL)
	if len(verdicts) > 0 {
		detail += " (" + strings.Join(verdicts, ", ") + ")"
	}
	if len(asked) > 0 {
		detail += "; asked " + strings.Join(asked, ", ") + " to review again"
	}
	return strings.Join(append([]string{detail}, notes...), "; ")
}

func pluralY(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}
