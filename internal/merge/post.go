package merge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/grade"
)

// replyMutation answers an inline review thread.
const replyMutation = `mutation($thread: ID!, $body: String!) {
  addPullRequestReviewThreadReply(input: {pullRequestReviewThreadId: $thread, body: $body}) {
    comment { id }
  }
}`

// postReplies posts the worker's replies to t's last review PR round once the job is back in
// merging with its PR (t.PR): each inline-thread reply on its thread, the replies to review bodies
// in one PR comment, each under @<author>; then it asks each reviewer who requested changes to
// review again. Each posted key is recorded as it goes, so a restart posts only what is left, and
// the round is marked done and the replies file removed at the end. It says what it did for the
// event log, "" when nothing was pending. A failure to post is an error, retried next pass; one to
// re-request review is a note in the detail.
func (w *Watcher) postReplies(ctx context.Context, t subject) (string, error) {
	root := w.Config.Root
	rec, pending, err := pendingReplies(root, t.ID)
	if err != nil || !pending || t.PR == "" {
		return "", err
	}
	round, err := mergingRound(root, t.ID)
	if err != nil || round <= rec.Replies.Round {
		return "", err
	}
	path := MergeRecordPath(root, t.ID)
	rr := rec.Replies
	save := func() error { return saveRecord(path, rec) }
	replies, err := loadReplies(root, t.ID.Job, *rr)
	if err != nil {
		// Nothing rotor can post, and waiting won't change it.
		rr.Done = true
		if err := save(); err != nil {
			return "", err
		}
		return "PR review replies not posted: " + err.Error(), nil
	}
	host, _, _, _, err := splitPR(t.PR)
	if err != nil {
		return "", err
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
			return "", fmt.Errorf("reply on review thread %s of PR %s: %w", r.Key, t.PR, err)
		}
		rr.Posted = append(rr.Posted, r.Key)
		if err := save(); err != nil {
			return "", err
		}
	}
	if len(bodies) > 0 {
		parts := make([]string, len(bodies))
		for i, r := range bodies {
			parts[i] = fmt.Sprintf("@%s %s", point(r.Key).Author, strings.TrimSpace(r.Reply))
		}
		if _, err := w.GH.Run(ctx, root, "pr", "comment", t.PR, "--body", strings.Join(parts, "\n\n")); err != nil {
			return "", fmt.Errorf("reply to the reviews of PR %s: %w", t.PR, err)
		}
		for _, r := range bodies {
			rr.Posted = append(rr.Posted, r.Key)
		}
		if err := save(); err != nil {
			return "", err
		}
	}
	var asked, failed []string
	for _, login := range rr.Rerequest {
		if _, err := w.GH.Run(ctx, root, "pr", "edit", t.PR, "--add-reviewer", login); err != nil {
			failed = append(failed, fmt.Sprintf("couldn't ask @%s to review again: %s", login, firstLine(err.Error())))
			continue
		}
		asked = append(asked, "@"+login)
	}
	rr.Done = true
	if err := save(); err != nil {
		return "", err
	}
	if err := os.Remove(RepliesPath(root, t.ID.Job)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return repliesDetail(t.PR, replies, asked, failed), nil
}

// repliesDetail is the event-log line for the replies posted on prURL: how many, by verdict, and
// who was asked to review again.
func repliesDetail(prURL string, replies []Reply, asked, failed []string) string {
	count := map[string]int{}
	for _, r := range replies {
		count[r.Verdict]++
	}
	var verdicts []string
	for _, v := range []string{grade.VerdictFixed, grade.VerdictDeclined, grade.VerdictAsked} {
		if count[v] > 0 {
			verdicts = append(verdicts, fmt.Sprintf("%d %s", count[v], v))
		}
	}
	detail := fmt.Sprintf("posted %d repl%s to the review of PR %s (%s)", len(replies), pluralY(len(replies)), prURL, strings.Join(verdicts, ", "))
	if len(asked) > 0 {
		detail += "; asked " + strings.Join(asked, ", ") + " to review again"
	}
	return strings.Join(append([]string{detail}, failed...), "; ")
}

func pluralY(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}
