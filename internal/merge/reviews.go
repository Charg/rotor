package merge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/grade"
)

// ReviewChangesRequested is the reviewDecision (and review state) gh reports when a reviewer asked
// for changes.
const ReviewChangesRequested = "CHANGES_REQUESTED"

// ReviewCommented is the state of a review that only comments.
const ReviewCommented = "COMMENTED"

// reviewsQuery reads a PR's reviews requesting changes or commenting, its review threads (GraphQL:
// gh has no other way to tell resolved threads apart) and the account gh runs as (viewer), whose
// own reviews are rotor's replies.
const reviewsQuery = `query($owner: String!, $name: String!, $number: Int!) {
  viewer { login }
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(last: 50, states: [CHANGES_REQUESTED, COMMENTED]) {
        nodes { id state author { __typename login } authorAssociation body commit { oid } }
      }
      reviewThreads(first: 100) {
        nodes {
          id isResolved path line originalLine
          comments(first: 50) { nodes { author { __typename login } authorAssociation body pullRequestReview { id } } }
        }
      }
    }
  }
}`

type ghAuthor struct {
	Login string `json:"login"`
	// Typename is the account's GraphQL type: "User", "Bot", ...
	Typename string `json:"__typename"`
}

type prReview struct {
	ID                string   `json:"id"`
	State             string   `json:"state"`
	Author            ghAuthor `json:"author"`
	AuthorAssociation string   `json:"authorAssociation"`
	Body              string   `json:"body"`
	Commit            struct {
		OID string `json:"oid"`
	} `json:"commit"`
}

type reviewThread struct {
	ID           string `json:"id"`
	IsResolved   bool   `json:"isResolved"`
	Path         string `json:"path"`
	Line         int    `json:"line"`
	OriginalLine int    `json:"originalLine"`
	Comments     struct {
		Nodes []struct {
			Author            ghAuthor `json:"author"`
			AuthorAssociation string   `json:"authorAssociation"`
			Body              string   `json:"body"`
			PullRequestReview struct {
				ID string `json:"id"`
			} `json:"pullRequestReview"`
		} `json:"nodes"`
	} `json:"comments"`
}

type reviewsReply struct {
	Data struct {
		Viewer     ghAuthor `json:"viewer"`
		Repository struct {
			PullRequest struct {
				Reviews struct {
					Nodes []prReview `json:"nodes"`
				} `json:"reviews"`
				ReviewThreads struct {
					Nodes []reviewThread `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
}

// unsentReviews bounces t to its worker with the reviews on head that no worker has been sent yet
// (a PR round, see prBounce): those requesting changes or only commenting, whatever the PR's
// reviewDecision, not by the account gh runs as (rotor's own replies), with a body or an unresolved
// inline thread they started. The worker gets each review's body and those threads' comments. A
// review on the head rotor's own `gh pr update-branch` replaced counts as on head. It reports
// whether it acted: reviews on older heads, already sent or with nothing to answer leave the PR to
// the checks.
func (w *Watcher) unsentReviews(ctx context.Context, t subject, target Target, head string) (bool, error) {
	root := w.Config.Root
	rec, err := loadRecord[MergeRecord](MergeRecordPath(root, t.ID))
	if err != nil {
		return false, err
	}
	round, err := mergingRound(root, t.ID)
	if err != nil {
		return false, err
	}
	if rec.Sent && rec.Round == round && rec.Reason == reasonReview {
		// Sent, but the board stopped before the job moved: finish the bounce.
		changes := rec.Replies != nil && len(rec.Replies.Rerequest) > 0
		return true, w.prBounce(ctx, t, target, reasonReview, reviewStatus(changes), reviewWhat(t.PR, changes), nil, nil)
	}
	if rec.Replies != nil && !rec.Replies.Done && len(rec.Replies.Points) > 0 {
		// The last round's replies aren't all up yet (postReplies retries them): a new round would
		// replace them, so it waits.
		return false, nil
	}
	reply, err := w.readReviews(ctx, t.PR)
	if err != nil {
		return false, err
	}
	notes, comments := pendingReviews(reply, rec, head, w.Config.TrustedReviewers)
	if len(notes) == 0 {
		return false, nil
	}
	ids := make([]string, len(notes))
	changes := false
	for i, n := range notes {
		ids[i] = n.ID
		changes = changes || n.State == ReviewChangesRequested
	}
	replies := replyRound(round, notes, comments)
	mark := func(r *MergeRecord, msg string) {
		replies.Message = msg
		r.Reviews = append(r.Reviews, ids...)
		r.Replies = &replies
	}
	return true, w.prBounce(ctx, t, target, reasonReview, reviewStatus(changes), reviewWhat(t.PR, changes), mark, func(n, limit int) string {
		return grade.JobReviewFeedback(grade.PRReview{
			URL: t.PR, Reviews: notes, Comments: comments, ChangesRequested: changes,
			Replies: RepliesPath(root, t.ID.Job), Verify: w.Config.Verify, Round: n, Limit: limit,
		})
	})
}

// replyRound is the review points of notes and comments, sent in the stay in merging round: each
// review with a body and each thread, and who to ask to review again (the authors of reviews
// requesting changes).
func replyRound(round int, notes []grade.ReviewNote, comments []grade.ReviewComment) ReplyRound {
	r := ReplyRound{Round: round}
	for _, n := range notes {
		if strings.TrimSpace(n.Body) != "" {
			r.Points = append(r.Points, ReplyPoint{Key: n.ID, Author: n.Author})
		}
		if n.State == ReviewChangesRequested && !slices.Contains(r.Rerequest, n.Author) {
			r.Rerequest = append(r.Rerequest, n.Author)
		}
	}
	for _, c := range comments {
		if !slices.ContainsFunc(r.Points, func(p ReplyPoint) bool { return p.Key == c.Thread }) {
			r.Points = append(r.Points, ReplyPoint{Key: c.Thread, Thread: true, Author: c.Author})
		}
	}
	return r
}

// reviewStatus is the Status label a review round's bounce marks the PR's snapshot with.
func reviewStatus(changes bool) string {
	if changes {
		return StatusChangesRequested
	}
	return StatusReviewComments
}

// reviewWhat names the PR and why its review round bounced.
func reviewWhat(prURL string, changes bool) string {
	if changes {
		return fmt.Sprintf("PR %s has changes requested", prURL)
	}
	return fmt.Sprintf("PR %s has review comments", prURL)
}

// trustedAssociations are the authorAssociation values of the accounts whose reviews rotor acts on:
// the repository's owner, its organisation's members and its collaborators.
var trustedAssociations = []string{"OWNER", "MEMBER", "COLLABORATOR"}

// trusted reports whether rotor acts on what author, of authorAssociation assoc, writes on a PR: a
// trusted association, or a login in trustedLogins. An entry ending in "[bot]" matches only a Bot
// account of that name, so a user can't pass for a trusted bot by registering its bare name.
func trusted(author ghAuthor, assoc string, trustedLogins []string) bool {
	if slices.Contains(trustedAssociations, assoc) {
		return true
	}
	login := strings.TrimSuffix(author.Login, "[bot]")
	return login != "" && slices.ContainsFunc(trustedLogins, func(l string) bool {
		if bare, bot := strings.CutSuffix(l, "[bot]"); bot {
			return author.Typename == "Bot" && bare == login
		}
		return l == login
	})
}

// pendingReviews picks from reply the reviews to send (see unsentReviews) and the trusted
// comments of the unresolved threads they started. Only trusted authors' reviews and comments
// count: on a public repository anyone can review, and what they write reaches the worker agent.
func pendingReviews(reply reviewsReply, rec MergeRecord, head string, trustedLogins []string) ([]grade.ReviewNote, []grade.ReviewComment) {
	pr := reply.Data.Repository.PullRequest
	viewer := reply.Data.Viewer.Login
	threads := map[string][]reviewThread{}
	for _, th := range pr.ReviewThreads.Nodes {
		if !th.IsResolved && len(th.Comments.Nodes) > 0 {
			id := th.Comments.Nodes[0].PullRequestReview.ID
			threads[id] = append(threads[id], th)
		}
	}
	var notes []grade.ReviewNote
	var comments []grade.ReviewComment
	for _, r := range pr.Reviews.Nodes {
		onHead := r.Commit.OID == head || (rec.Updated != "" && r.Commit.OID == rec.Updated)
		switch {
		case !onHead, slices.Contains(rec.Reviews, r.ID), viewer != "" && r.Author.Login == viewer:
			continue
		case !trusted(r.Author, r.AuthorAssociation, trustedLogins):
			continue
		case r.State != ReviewChangesRequested && r.State != ReviewCommented:
			continue
		case strings.TrimSpace(r.Body) == "" && len(threads[r.ID]) == 0:
			continue
		}
		notes = append(notes, grade.ReviewNote{ID: r.ID, State: r.State, Author: r.Author.Login, Body: r.Body})
		for _, th := range threads[r.ID] {
			line := th.Line
			if line == 0 {
				line = th.OriginalLine
			}
			for _, c := range th.Comments.Nodes {
				if !trusted(c.Author, c.AuthorAssociation, trustedLogins) {
					continue
				}
				comments = append(comments, grade.ReviewComment{
					Thread: th.ID, Author: c.Author.Login, Path: th.Path, Line: line, Body: c.Body,
				})
			}
		}
	}
	return notes, comments
}

// readReviews runs reviewsQuery for the PR at prURL.
func (w *Watcher) readReviews(ctx context.Context, prURL string) (reviewsReply, error) {
	var reply reviewsReply
	host, owner, name, number, err := splitPR(prURL)
	if err != nil {
		return reply, err
	}
	// gh api goes to github.com unless told the host; it doesn't infer it from the repository.
	out, err := w.GH.Run(ctx, w.Config.Root, "api", "graphql", "--hostname", host, "-f", "query="+reviewsQuery,
		"-F", "owner="+owner, "-F", "name="+name, "-F", "number="+number)
	if err != nil {
		return reply, fmt.Errorf("read PR %s reviews: %w", prURL, err)
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return reply, fmt.Errorf("gh api graphql: %w", err)
	}
	return reply, nil
}

// splitPR splits a PR URL, https://<host>/<owner>/<name>/pull/<number>.
func splitPR(prURL string) (host, owner, name, number string, err error) {
	u, err := url.Parse(prURL)
	if err != nil {
		return "", "", "", "", err
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if u.Host == "" || len(parts) < 4 || parts[len(parts)-2] != "pull" {
		return "", "", "", "", fmt.Errorf("%s: not a PR URL", prURL)
	}
	parts = parts[len(parts)-4:]
	return u.Host, parts[0], parts[1], parts[3], nil
}
