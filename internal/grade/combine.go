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
// Feedback, told to submit the feature rather than a ticket.
func FeatureChecksFeedback(attempt, limit int, feedback string) string {
	return fmt.Sprintf("rotor: revision attempt %d/%d. The feedback follows; address it, commit each fix with the "+
		"`%s` trailer of the ticket it belongs to, update $ROTOR_RESULT and run `rotor feature submit` again.\n\n%s",
		attempt, limit, feature.TrailerKey+": <NNNNN>/<NN>", feedback)
}

func plural(n int, suffix string) string {
	if n == 1 {
		return ""
	}
	return suffix
}
