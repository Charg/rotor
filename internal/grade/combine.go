package grade

import (
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Combine is a job's verdict from its tickets' verdicts: failed if any is failed,
// needs_revision if any needs revision, else satisfied. No verdicts at all is satisfied: a job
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

// TicketFeedback is one ticket's grader feedback, as a job's worker gets it.
type TicketFeedback struct {
	ID       ticket.ID
	Title    string
	Feedback string
}

// JobFeedback is the message a job's worker gets when its graders ask for revision: a line
// naming the attempt and the tickets sent back to ready, then each ticket's feedback verbatim under
// a heading of its own, in the order given.
func JobFeedback(attempt, limit int, items []TicketFeedback) string {
	nums := make([]string, len(items))
	for i, it := range items {
		nums[i] = fmt.Sprintf("%02d", it.ID.Number)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "rotor: revision attempt %d/%d. The graders sent ticket%s %s back to ready; their feedback "+
		"follows, by ticket. For each one: address it, commit with the ticket's `%s: <NNNNN>/<NN>` trailer and run "+
		"`rotor ticket done <NN>`. Then verify, update $ROTOR_RESULT and run `rotor job submit` again.",
		attempt, limit, plural(len(items), "s"), strings.Join(nums, ", "), job.TrailerKey)
	for _, it := range items {
		fmt.Fprintf(&b, "\n\n## %s: %s\n\n%s", it.ID, it.Title, strings.TrimSpace(it.Feedback))
	}
	return b.String()
}

// JobChecksFeedback is the message a job's worker gets when its PR's required checks fail:
// a line naming the attempt, then the feedback verbatim.
func JobChecksFeedback(attempt, limit int, feedback string) string {
	return fmt.Sprintf("rotor: revision attempt %d/%d. The feedback follows; address it, commit each fix with the "+
		"`%s` trailer of the ticket it belongs to, update $ROTOR_RESULT and run `rotor job submit` again.\n\n%s",
		attempt, limit, job.TrailerKey+": <NNNNN>/<NN>", feedback)
}

// PRConflict is what a job's worker is told when its PR conflicts with the default branch, or,
// with no URL, when a local accept (merge_policy local) found its branch conflicts with it.
type PRConflict struct {
	// URL is the PR's; "" for a local accept. Remote is "" when the worker merges the local Base.
	URL, Remote, Base, Branch string
	// Files are the conflicting files, or a note saying why rotor couldn't list them.
	Files string
	// Verify are the project's verify commands.
	Verify       []string
	Round, Limit int
}

// JobConflictFeedback is the message a job's worker gets when its PR (or, with no URL, its local
// accept) conflicts with the default branch: how to merge it in, keeping both sides' intent, and
// resubmit.
func JobConflictFeedback(c PRConflict) string {
	upstream, fetch := c.Base, ""
	if c.Remote != "" {
		upstream, fetch = c.Remote+"/"+c.Base, "`git fetch "+c.Remote+"` and "
	}
	head := fmt.Sprintf("rotor: PR %s conflicts with %s and can't merge (PR round %d/%d).", c.URL, c.Base, c.Round, c.Limit)
	if c.URL == "" {
		head = fmt.Sprintf("rotor: merging %s into %s conflicts, so the job couldn't be accepted (round %d/%d of max_pr_rounds).",
			c.Branch, c.Base, c.Round, c.Limit)
	}
	return fmt.Sprintf(`%s
Main moved under the job; conflicting files: %s.

1. %s`+"`git merge %s`"+` into %s. Merge, don't rebase, and
   never force-push: the per-ticket commits must keep their hashes and trailers.
2. For each conflict, find out what %s changed and why
   (`+"`git log -p %s..%s -- <file>`"+`) and keep both intents. Don't just take your
   side. If main's change makes a ticket obsolete or contradicts the spec, run
   `+"`rotor job ask \"<question>\"`"+` and stop.
3. Commit the merge. Fixes beyond conflict markers go in a follow-up commit with the trailer of
   the ticket they belong to.
4. Run the verify commands until they pass: %s.
5. Add a "Merged %s" note to $ROTOR_RESULT listing what conflicted and how you resolved it,
   then run `+"`rotor job submit`"+`.`,
		head, c.Files,
		fetch, upstream, c.Branch,
		c.Base, c.Branch, upstream,
		VerifyList(c.Verify), c.Base)
}

// ReleasedJob is an active job whose declared touches overlap a merging job's: a diff_holds
// release let it start while that job's PR waited (job.Overlap).
type ReleasedJob struct {
	ID, Title string
	Touches   []string
}

// ReleasedNote is what a job sent back from merging is told about the jobs released past it: each
// one and its touches, and to keep out of them or raise a concern. It is "" when there are none,
// so the send-back's message is unchanged.
func ReleasedNote(jobs []ReleasedJob) string {
	if len(jobs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nWhile your PR waited, rotor started these jobs, whose touches overlap yours, because your " +
		"branch's diff missed them. Keep this round's changes out of their paths; if the fix needs one, " +
		"don't make it: run `rotor concern \"<title>\" --touches <glob>` for it and say so in $ROTOR_RESULT.\n")
	for _, j := range jobs {
		g := make([]string, len(j.Touches))
		for i, t := range j.Touches {
			g[i] = "`" + t + "`"
		}
		fmt.Fprintf(&b, "\n- %s %s: %s", j.ID, j.Title, strings.Join(g, ", "))
	}
	return b.String()
}

// PRReview is what a job's worker is told when reviewers request changes on its PR or comment on
// it.
type PRReview struct {
	URL string
	// ChangesRequested: at least one review requested changes; else they only commented.
	ChangesRequested bool
	Reviews          []ReviewNote
	Comments         []ReviewComment
	// Replies is the absolute path of the replies file the worker writes (merge.RepliesPath).
	Replies      string
	Verify       []string
	Round, Limit int
}

// ReviewNote is one review: its GitHub node ID, its state (CHANGES_REQUESTED or COMMENTED), its
// author and its body. A review with a body is a review point keyed by its ID.
type ReviewNote struct {
	ID, State, Author, Body string
}

// ReviewComment is one comment of an unresolved inline thread such a review started; Thread is the
// thread's GitHub node ID, the review point's key.
type ReviewComment struct {
	Thread, Author, Path, Body string
	Line                       int
}

// Review point verdicts, as the worker writes them in the replies file.
const (
	VerdictFixed    = "fixed"
	VerdictDeclined = "declined"
	VerdictAsked    = "asked"
)

// JobReviewFeedback is the message a job's worker gets when reviewers request changes on its PR
// or comment on it: judge each point on its merits (fix it, push back, or ask a person), write one
// reply per point to the replies file, then each review's body and its unresolved inline threads,
// verbatim, each under its key.
func JobReviewFeedback(r PRReview) string {
	var b strings.Builder
	what := "has review comments"
	if r.ChangesRequested {
		what = "has changes requested"
	}
	fmt.Fprintf(&b, `rotor: PR %s %s (PR round %d/%d). The review follows.

Judge each point below on its merits; don't just do what the reviewer asks. For each one choose:

- %s: it is a real problem. Fix it and commit with the `+"`%s: <NNNNN>/<NN>`"+` trailer of the
  ticket it belongs to. The reply says what changed and names the commit.
- %s: it isn't needed (a style preference, out of the job's scope, or wrong). Leave the code;
  the reply gives the reason in a sentence or two.
- %s: only a person can decide it. Run `+"`rotor job ask \"<question>\"`"+` and stop; once
  answered, act on the answer and reply.

1. Work through the points. A round with no commits is fine when you decline every point.
2. Write one reply per point to %s, a JSON list with an entry for every key below:

   [{"key": "<key>", "verdict": "%s", "reply": "Renamed the flag to --dry-run in abc1234."}]

   rotor posts each reply on the PR after your next submit. Write it for the reviewer: plain and
   brief, with no rotor jargon. Don't comment on the PR yourself.
3. If you changed code, run the verify commands until they pass: %s.
4. Add a "Review" note to $ROTOR_RESULT saying how you handled each point, then run
   `+"`rotor job submit`"+`.`, r.URL, what, r.Round, r.Limit,
		VerdictFixed, job.TrailerKey, VerdictDeclined, VerdictAsked,
		r.Replies, VerdictFixed, VerifyList(r.Verify))
	for _, n := range r.Reviews {
		if body := strings.TrimSpace(n.Body); body != "" {
			fmt.Fprintf(&b, "\n\n## Review by @%s (key %s)\n\n%s", n.Author, n.ID, body)
		}
	}
	if len(r.Comments) > 0 {
		b.WriteString("\n\n## Inline comments")
		thread := ""
		for _, c := range r.Comments {
			if c.Thread != thread || thread == "" {
				thread = c.Thread
				where := c.Path
				if c.Line > 0 {
					where += fmt.Sprintf(":%d", c.Line)
				}
				fmt.Fprintf(&b, "\n\n### %s (key %s)", where, c.Thread)
			}
			fmt.Fprintf(&b, "\n\n@%s: %s", c.Author, strings.TrimSpace(c.Body))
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

// UnitFeedback is the message job id's worker gets when its whole unit is sent back for
// revision: a line naming the attempt, who judged it and how to commit, then the feedback
// verbatim. With an agent grading mode a grader judged the job; otherwise rotor ran the verify
// commands and one failed. Its tickets stay done: the fixes are commits on top, with the job's
// bare-serial trailer when it has no tickets, else the trailer of the ticket each belongs to.
func UnitFeedback(attempt, limit int, id ticket.ID, grading job.Grading, ticketless bool, feedback string) string {
	trailer := fmt.Sprintf("`%s: %s`", job.TrailerKey, id)
	if !ticketless {
		trailer = fmt.Sprintf("the `%s: %s/<NN>` trailer of the ticket it belongs to", job.TrailerKey, id)
	}
	judged := "The grader judged the whole job and asks for a revision; its feedback follows."
	if !grading.Agent() {
		judged = "rotor ran the verify commands and one failed; its output follows."
	}
	return fmt.Sprintf("rotor: revision attempt %d/%d. %s Address it and commit each fix with %s. Then verify, "+
		"update $ROTOR_RESULT and run `rotor job submit` again.\n\n%s",
		attempt, limit, judged, trailer, strings.TrimSpace(feedback))
}

// ReportFeedback is what the worker of a kind that delivers a report (a spike) is sent when its
// grader asks for a revision, attempt of limit: there are no trailers to name, only the report to
// update.
func ReportFeedback(attempt, limit int, feedback string) string {
	return fmt.Sprintf("rotor: revision attempt %d/%d. The grader judged the report and asks for a revision; its "+
		"feedback follows. Address it (answer what is missing with evidence, and fix the "+
		"## Conclusion and the proposals in $ROTOR_PROPOSALS), update $ROTOR_RESULT and run `rotor job submit` again.\n\n%s",
		attempt, limit, strings.TrimSpace(feedback))
}
