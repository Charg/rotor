package grade_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/feature"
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

func TestUnitFeedback(t *testing.T) {
	id := ticket.FeatureID(7)
	got := grade.UnitFeedback(1, 3, id, feature.GradeWholeUnit, true, "fix it\n")
	want := "rotor: revision attempt 1/3. The grader judged the whole feature and asks for a revision; its feedback " +
		"follows. Address it and commit each fix with `Rotor-Ticket: 00007`. Then verify, update $ROTOR_RESULT and " +
		"run `rotor feature submit` again.\n\nfix it"
	if got != want {
		t.Errorf("agent-graded feedback =\n%s\nwant\n%s", got, want)
	}

	got = grade.UnitFeedback(2, 3, id, feature.GradeVerify, false, "Verify command `just test` failed.\n")
	want = "rotor: revision attempt 2/3. rotor ran the verify commands and one failed; its output follows. Address it " +
		"and commit each fix with the `Rotor-Ticket: 00007/<NN>` trailer of the ticket it belongs to. Then verify, " +
		"update $ROTOR_RESULT and run `rotor feature submit` again.\n\nVerify command `just test` failed."
	if got != want {
		t.Errorf("verify-graded feedback =\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(strings.ToLower(got), "grader") {
		t.Errorf("verify-graded feedback mentions a grader:\n%s", got)
	}
}

func TestFeatureConflictFeedback(t *testing.T) {
	got := grade.FeatureConflictFeedback(grade.PRConflict{
		URL: "https://github.com/o/r/pull/33", Remote: "origin", Base: "main", Branch: "rotor/00003-x",
		Files: "a.go, b.go", Verify: []string{"just lint", "just test"}, Round: 1, Limit: 3,
	})
	for _, want := range []string{
		"rotor: PR https://github.com/o/r/pull/33 conflicts with main and can't merge (PR round 1/3).",
		"conflicting files: a.go, b.go.",
		"`git fetch origin` and `git merge origin/main` into rotor/00003-x.",
		"never force-push",
		"`git log -p rotor/00003-x..origin/main -- <file>`",
		"`rotor feature ask \"<question>\"`",
		"pass: `just lint`; `just test`.",
		`"Merged main" note to $ROTOR_RESULT`,
		"`rotor feature submit`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q:\n%s", want, got)
		}
	}
	if got := grade.VerifyList(nil); got != "the project's tests and linters" {
		t.Errorf("VerifyList(nil) = %q", got)
	}
}

func TestFeatureReviewFeedback(t *testing.T) {
	got := grade.FeatureReviewFeedback(grade.PRReview{
		URL: "https://github.com/o/r/pull/7", Round: 2, Limit: 3, Verify: []string{"just test"},
		Reviews:  []grade.ReviewNote{{Author: "alice", Body: "Rename the flag.\n"}, {Author: "bob"}},
		Comments: []grade.ReviewComment{{Author: "alice", Path: "a.go", Line: 12, Body: "Typo here."}, {Author: "bob", Path: "b.go", Body: "Why?"}},
	})
	for _, want := range []string{
		"rotor: PR https://github.com/o/r/pull/7 has changes requested (PR round 2/3).",
		"`Rotor-Ticket: <NNNNN>/<NN>` trailer", "`rotor feature ask \"<question>\"`", "pass: `just test`.",
		"$ROTOR_RESULT", "`rotor feature submit`",
		"## Review by @alice\n\nRename the flag.", "## Review by @bob\n\n(no summary",
		"### a.go:12 (@alice)\n\nTypo here.", "### b.go (@bob)\n\nWhy?",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q:\n%s", want, got)
		}
	}
}
