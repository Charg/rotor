package grade_test

import (
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/ticket"
)

func TestCombine(t *testing.T) {
	const (
		s = grade.Satisfied
		r = grade.NeedsRevision
		f = grade.Failed
	)
	tests := []struct {
		name     string
		verdicts []string
		want     string
	}{
		{"no tickets", nil, s},
		{"one satisfied", []string{s}, s},
		{"all satisfied", []string{s, s, s}, s},
		{"one needs revision", []string{s, r, s}, r},
		{"several need revision", []string{r, r}, r},
		{"one failed", []string{s, s, f}, f},
		{"failed beats revision", []string{r, f, r}, f},
		{"failed first", []string{f, r, s}, f},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := grade.Combine(tt.verdicts); got != tt.want {
				t.Errorf("Combine(%q) = %q, want %q", tt.verdicts, got, tt.want)
			}
		})
	}
}

func TestFeatureFeedback(t *testing.T) {
	got := grade.FeatureFeedback(2, 3, []grade.TicketFeedback{
		{ID: ticket.ID{Feature: 3, Number: 2}, Title: "Two", Feedback: "fix two\n"},
		{ID: ticket.ID{Feature: 3, Number: 4}, Title: "Four", Feedback: "fix four:\n  details"},
	})
	want := "rotor: revision attempt 2/3. The graders sent tickets 02, 04 back to ready; their feedback follows, by ticket. " +
		"For each one: address it, commit with the ticket's `Rotor-Ticket: <NNNNN>/<NN>` trailer and run " +
		"`rotor ticket done <NN>`. Then verify, update $ROTOR_RESULT and run `rotor feature submit` again." +
		"\n\n## 00003/02: Two\n\nfix two" +
		"\n\n## 00003/04: Four\n\nfix four:\n  details"
	if got != want {
		t.Errorf("feedback =\n%s\nwant\n%s", got, want)
	}
}
