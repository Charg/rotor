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

// reviewsQuery reads a PR's reviews requesting changes and its review threads (GraphQL: gh has no
// other way to tell resolved threads apart).
const reviewsQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(last: 50, states: [CHANGES_REQUESTED]) {
        nodes { id author { login } body commit { oid } }
      }
      reviewThreads(first: 100) {
        nodes {
          isResolved path line originalLine
          comments(first: 50) { nodes { author { login } body pullRequestReview { id } } }
        }
      }
    }
  }
}`

type ghAuthor struct {
	Login string `json:"login"`
}

type prReview struct {
	ID     string   `json:"id"`
	Author ghAuthor `json:"author"`
	Body   string   `json:"body"`
	Commit struct {
		OID string `json:"oid"`
	} `json:"commit"`
}

type reviewThread struct {
	IsResolved   bool   `json:"isResolved"`
	Path         string `json:"path"`
	Line         int    `json:"line"`
	OriginalLine int    `json:"originalLine"`
	Comments     struct {
		Nodes []struct {
			Author            ghAuthor `json:"author"`
			Body              string   `json:"body"`
			PullRequestReview struct {
				ID string `json:"id"`
			} `json:"pullRequestReview"`
		} `json:"nodes"`
	} `json:"comments"`
}

type reviewsReply struct {
	Data struct {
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

// changesRequested bounces t to its worker with the reviews requesting changes on head that no
// worker has been sent yet, and their unresolved inline comments (a PR round, see prBounce). A
// review on the head rotor's own `gh pr update-branch` replaced counts as on head. It reports
// whether it acted: reviews on older heads, or already sent, leave the PR to the checks.
func (w *Watcher) changesRequested(ctx context.Context, t subject, target Target, head string) (bool, error) {
	root := w.Config.Root
	what := fmt.Sprintf("PR %s has changes requested", t.PR)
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
		return true, w.prBounce(ctx, t, target, reasonReview, what, nil, nil)
	}
	reply, err := w.readReviews(ctx, t.PR)
	if err != nil {
		return false, err
	}
	pr := reply.Data.Repository.PullRequest
	var reviews []prReview
	for _, r := range pr.Reviews.Nodes {
		onHead := r.Commit.OID == head || (rec.Updated != "" && r.Commit.OID == rec.Updated)
		if onHead && !slices.Contains(rec.Reviews, r.ID) {
			reviews = append(reviews, r)
		}
	}
	if len(reviews) == 0 {
		return false, nil
	}
	ids := make([]string, len(reviews))
	notes := make([]grade.ReviewNote, len(reviews))
	for i, r := range reviews {
		ids[i] = r.ID
		notes[i] = grade.ReviewNote{Author: r.Author.Login, Body: r.Body}
	}
	var comments []grade.ReviewComment
	for _, th := range pr.ReviewThreads.Nodes {
		if th.IsResolved || len(th.Comments.Nodes) == 0 || !slices.Contains(ids, th.Comments.Nodes[0].PullRequestReview.ID) {
			continue
		}
		line := th.Line
		if line == 0 {
			line = th.OriginalLine
		}
		for _, c := range th.Comments.Nodes {
			comments = append(comments, grade.ReviewComment{Author: c.Author.Login, Path: th.Path, Line: line, Body: c.Body})
		}
	}
	mark := func(r *MergeRecord) { r.Reviews = append(r.Reviews, ids...) }
	return true, w.prBounce(ctx, t, target, reasonReview, what, mark, func(n, limit int) string {
		return grade.JobReviewFeedback(grade.PRReview{
			URL: t.PR, Reviews: notes, Comments: comments, Verify: w.Config.Verify, Round: n, Limit: limit,
		})
	})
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
