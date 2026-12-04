package grade

import (
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// Combine is a feature's verdict from its tickets' verdicts: failed if any is failed,
// needs_revision if any needs revision, else satisfied. No verdicts at all is satisfied: a feature
// with no tickets has nothing left to judge.
func Combine(verdicts []string) string {
	out := Satisfied
	for _, v := range verdicts {
		switch v {
		case Failed:
			return Failed
		case NeedsRevision:
			out = NeedsRevision
		}
	}
	return out
}

// TicketFeedback is one ticket's grader feedback, as a feature's worker gets it.
type TicketFeedback struct {
	ID       ticket.ID
	Title    string
	Feedback string
}

// FeatureFeedback is the message a feature's worker gets when its graders ask for revision: a line
// naming the attempt and the tickets sent back to ready, then each ticket's feedback verbatim under
// a heading of its own, in the order given.
func FeatureFeedback(attempt, limit int, items []TicketFeedback) string {
	nums := make([]string, len(items))
	for i, it := range items {
		nums[i] = fmt.Sprintf("%02d", it.ID.Number)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "rotor: revision attempt %d/%d. The graders sent ticket%s %s back to ready; their feedback "+
		"follows, by ticket. For each one: address it, commit with the ticket's `%s: <NNNNN>/<NN>` trailer and run "+
		"`rotor ticket done <NN>`. Then verify, update $ROTOR_RESULT and run `rotor feature submit` again.",
		attempt, limit, plural(len(items), "s"), strings.Join(nums, ", "), feature.TrailerKey)
	for _, it := range items {
		fmt.Fprintf(&b, "\n\n## %s: %s\n\n%s", it.ID, it.Title, strings.TrimSpace(it.Feedback))
	}
	return b.String()
}

// FeatureChecksFeedback is the message a feature's worker gets when its PR's required checks fail:
// a line naming the attempt, then the feedback verbatim.
func FeatureChecksFeedback(attempt, limit int, feedback string) string {
	return fmt.Sprintf("rotor: revision attempt %d/%d. The feedback follows; address it, commit each fix with the "+
		"`%s` trailer of the ticket it belongs to, update $ROTOR_RESULT and run `rotor feature submit` again.\n\n%s",
		attempt, limit, feature.TrailerKey+": <NNNNN>/<NN>", feedback)
}

// PRConflict is what a feature's worker is told when its PR conflicts with the default branch.
type PRConflict struct {
	URL, Remote, Base, Branch string
	// Files are the conflicting files, or a note saying why rotor couldn't list them.
	Files string
	// Verify are the project's verify commands.
	Verify       []string
	Round, Limit int
}

// FeatureConflictFeedback is the message a feature's worker gets when its PR conflicts with the
// default branch: how to merge it in, keeping both sides' intent, and resubmit.
func FeatureConflictFeedback(c PRConflict) string {
	upstream := c.Remote + "/" + c.Base
	return fmt.Sprintf(`rotor: PR %s conflicts with %s and can't merge (PR round %d/%d).
Main moved under the feature; conflicting files: %s.

1. `+"`git fetch %s`"+` and `+"`git merge %s`"+` into %s. Merge, don't rebase, and
   never force-push: the per-ticket commits must keep their hashes and trailers.
2. For each conflict, find out what %s changed and why
   (`+"`git log -p %s..%s -- <file>`"+`) and keep both intents. Don't just take your
   side. If main's change makes a ticket obsolete or contradicts the spec, run
   `+"`rotor feature ask \"<question>\"`"+` and stop.
3. Commit the merge. Fixes beyond conflict markers go in a follow-up commit with the trailer of
   the ticket they belong to.
4. Run the verify commands until they pass: %s.
5. Add a "Merged %s" note to $ROTOR_RESULT listing what conflicted and how you resolved it,
   then run `+"`rotor feature submit`"+`.`,
		c.URL, c.Base, c.Round, c.Limit, c.Files,
		c.Remote, upstream, c.Branch,
		c.Base, c.Branch, upstream,
		VerifyList(c.Verify), c.Base)
}

// PRReview is what a feature's worker is told when a reviewer requests changes on its PR.
type PRReview struct {
	URL          string
	Reviews      []ReviewNote
	Comments     []ReviewComment
	Verify       []string
	Round, Limit int
}

// ReviewNote is one review that requested changes.
type ReviewNote struct {
	Author, Body string
}

// ReviewComment is one unresolved inline comment of such a review.
type ReviewComment struct {
	Author, Path, Body string
	Line               int
}

// FeatureReviewFeedback is the message a feature's worker gets when a reviewer requests changes on
// its PR: what to do, then each review's body and its unresolved inline comments, verbatim.
func FeatureReviewFeedback(r PRReview) string {
	var b strings.Builder
	fmt.Fprintf(&b, `rotor: PR %s has changes requested (PR round %d/%d). The review follows.

1. Address each point below. Commit each fix with the `+"`%s: <NNNNN>/<NN>`"+` trailer of the ticket
   it belongs to. A point that needs a person's decision goes to
   `+"`rotor feature ask \"<question>\"`"+`; then stop.
2. Run the verify commands until they pass: %s.
3. Add a "Review" note to $ROTOR_RESULT saying how you addressed each point, then run
   `+"`rotor feature submit`"+`.`, r.URL, r.Round, r.Limit, feature.TrailerKey, VerifyList(r.Verify))
	for _, n := range r.Reviews {
		body := strings.TrimSpace(n.Body)
		if body == "" {
			body = "(no summary: see the inline comments)"
		}
		fmt.Fprintf(&b, "\n\n## Review by @%s\n\n%s", n.Author, body)
	}
	if len(r.Comments) > 0 {
		b.WriteString("\n\n## Inline comments")
		for _, c := range r.Comments {
			where := c.Path
			if c.Line > 0 {
				where += fmt.Sprintf(":%d", c.Line)
			}
			fmt.Fprintf(&b, "\n\n### %s (@%s)\n\n%s", where, c.Author, strings.TrimSpace(c.Body))
		}
	}
	return b.String()
}

// VerifyList renders verify commands for a message: "`just lint`; `just test`", or a stand-in when
// the project configures none.
func VerifyList(verify []string) string {
	if len(verify) == 0 {
		return "the project's tests and linters"
	}
	quoted := make([]string, len(verify))
	for i, v := range verify {
		quoted[i] = "`" + v + "`"
	}
	return strings.Join(quoted, "; ")
}

func plural(n int, suffix string) string {
	if n == 1 {
		return ""
	}
	return suffix
}

// UnitFeedback is the message feature id's worker gets when its whole unit is sent back for
// revision: a line naming the attempt, who judged it and how to commit, then the feedback
// verbatim. With an agent grading mode a grader judged the feature; otherwise rotor ran the verify
// commands and one failed. Its tickets stay done: the fixes are commits on top, with the feature's
// bare-serial trailer when it has no tickets, else the trailer of the ticket each belongs to.
func UnitFeedback(attempt, limit int, id ticket.ID, grading feature.Grading, ticketless bool, feedback string) string {
	trailer := fmt.Sprintf("`%s: %s`", feature.TrailerKey, id)
	if !ticketless {
		trailer = fmt.Sprintf("the `%s: %s/<NN>` trailer of the ticket it belongs to", feature.TrailerKey, id)
	}
	judged := "The grader judged the whole feature and asks for a revision; its feedback follows."
	if !grading.Agent() {
		judged = "rotor ran the verify commands and one failed; its output follows."
	}
	return fmt.Sprintf("rotor: revision attempt %d/%d. %s Address it and commit each fix with %s. Then verify, "+
		"update $ROTOR_RESULT and run `rotor feature submit` again.\n\n%s",
		attempt, limit, judged, trailer, strings.TrimSpace(feedback))
}

// ReportFeedback is what the worker of a kind that delivers a report (a spike) is sent when its
// grader asks for a revision, attempt of limit: there are no trailers to name, only the report to
// update.
func ReportFeedback(attempt, limit int, feedback string) string {
	return fmt.Sprintf("rotor: revision attempt %d/%d. The grader judged the report and asks for a revision; its "+
		"feedback follows. Address it (answer what is missing with evidence, and raise any follow-up not yet raised "+
		"with `rotor concern`), update $ROTOR_RESULT and run `rotor feature submit` again.\n\n%s",
		attempt, limit, strings.TrimSpace(feedback))
}
