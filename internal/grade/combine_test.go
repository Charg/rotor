package grade_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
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

func TestJobFeedback(t *testing.T) {
	got := grade.JobFeedback(2, 3, []grade.TicketFeedback{
		{ID: ticket.ID{Job: 3, Number: 2}, Title: "Two", Feedback: "fix two\n"},
		{ID: ticket.ID{Job: 3, Number: 4}, Title: "Four", Feedback: "fix four:\n  details"},
	})
	want := "rotor: revision attempt 2/3. The graders sent tickets 02, 04 back to ready; their feedback follows, by ticket. " +
		"For each one: address it, commit with the ticket's `Rotor-Ticket: <NNNNN>/<NN>` trailer and run " +
		"`rotor ticket done <NN>`. Then verify, update $ROTOR_RESULT and run `rotor job submit` again." +
		"\n\n## 00003/02: Two\n\nfix two" +
		"\n\n## 00003/04: Four\n\nfix four:\n  details"
	if got != want {
		t.Errorf("feedback =\n%s\nwant\n%s", got, want)
	}
}

func TestUnitFeedback(t *testing.T) {
	id := ticket.JobID(7)
	got := grade.UnitFeedback(1, 3, id, job.GradeWholeUnit, true, "fix it\n")
	want := "rotor: revision attempt 1/3. The grader judged the whole job and asks for a revision; its feedback " +
		"follows. Address it and commit each fix with `Rotor-Ticket: 00007`. Then verify, update $ROTOR_RESULT and " +
		"run `rotor job submit` again.\n\nfix it"
	if got != want {
		t.Errorf("agent-graded feedback =\n%s\nwant\n%s", got, want)
	}

	got = grade.UnitFeedback(2, 3, id, job.GradeVerify, false, "Verify command `just test` failed.\n")
	want = "rotor: revision attempt 2/3. rotor ran the verify commands and one failed; its output follows. Address it " +
		"and commit each fix with the `Rotor-Ticket: 00007/<NN>` trailer of the ticket it belongs to. Then verify, " +
		"update $ROTOR_RESULT and run `rotor job submit` again.\n\nVerify command `just test` failed."
	if got != want {
		t.Errorf("verify-graded feedback =\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(strings.ToLower(got), "grader") {
		t.Errorf("verify-graded feedback mentions a grader:\n%s", got)
	}
}

func TestJobConflictFeedback(t *testing.T) {
	got := grade.JobConflictFeedback(grade.PRConflict{
		URL: "https://github.com/o/r/pull/33", Remote: "origin", Base: "main", Branch: "rotor/00003-x",
		Files: "a.go, b.go", Verify: []string{"just lint", "just test"}, Round: 1, Limit: 3,
	})
	for _, want := range []string{
		"rotor: PR https://github.com/o/r/pull/33 conflicts with main and can't merge (PR round 1/3).",
		"conflicting files: a.go, b.go.",
		"`git fetch origin` and `git merge origin/main` into rotor/00003-x.",
		"never force-push",
		"`git log -p rotor/00003-x..origin/main -- <file>`",
		"`rotor job ask \"<question>\"`",
		"pass: `just lint`; `just test`.",
		`"Merged main" note to $ROTOR_RESULT`,
		"`rotor job submit`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q:\n%s", want, got)
		}
	}
	local := grade.JobConflictFeedback(grade.PRConflict{
		Base: "main", Branch: "rotor/00003-x", Files: "a.go", Verify: []string{"just test"}, Round: 2, Limit: 3,
	})
	for _, want := range []string{
		"rotor: merging rotor/00003-x into main conflicts, so the job couldn't be accepted (round 2/3 of max_pr_rounds).",
		"conflicting files: a.go.",
		"1. `git merge main` into rotor/00003-x.",
		"`git log -p rotor/00003-x..main -- <file>`",
		"`rotor job submit`",
	} {
		if !strings.Contains(local, want) {
			t.Errorf("local message lacks %q:\n%s", want, local)
		}
	}
	for _, gone := range []string{"PR ", "git fetch"} {
		if strings.Contains(local, gone) {
			t.Errorf("local message has %q:\n%s", gone, local)
		}
	}
	if got := grade.VerifyList(nil); got != "the project's tests and linters" {
		t.Errorf("VerifyList(nil) = %q", got)
	}
}

func TestJobReviewFeedback(t *testing.T) {
	got := grade.JobReviewFeedback(grade.PRReview{
		URL: "https://github.com/o/r/pull/7", ChangesRequested: true, Round: 2, Limit: 3, Verify: []string{"just test"},
		Replies: "/repo/state/replies/00007.json",
		Reviews: []grade.ReviewNote{
			{ID: "PRR_a", State: "CHANGES_REQUESTED", Author: "alice", Body: "Rename the flag.\n"},
			{ID: "PRR_b", State: "COMMENTED", Author: "bob"},
		},
		Comments: []grade.ReviewComment{
			{Thread: "PRRT_1", Author: "alice", Path: "a.go", Line: 12, Body: "Typo here."},
			{Thread: "PRRT_1", Author: "carol", Path: "a.go", Line: 12, Body: "Agreed."},
			{Thread: "PRRT_2", Author: "bob", Path: "b.go", Body: "Why?"},
		},
	})
	for _, want := range []string{
		"rotor: PR https://github.com/o/r/pull/7 has changes requested (PR round 2/3).",
		"on its merits", "- fixed:", "- declined:", "- asked:", "names the commit",
		"A round with no commits is fine when you decline every point.",
		"/repo/state/replies/00007.json", `"verdict": "fixed"`, "Don't comment on the PR yourself.",
		"`Rotor-Ticket: <NNNNN>/<NN>` trailer", "`rotor job ask \"<question>\"`", "pass: `just test`.",
		"$ROTOR_RESULT", "`rotor job submit`",
		"## Review by @alice (key PRR_a)\n\nRename the flag.",
		"### a.go:12 (key PRRT_1)\n\n@alice: Typo here.\n\n@carol: Agreed.", "### b.go (key PRRT_2)\n\n@bob: Why?",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "PRR_b") {
		t.Errorf("a review with no body is a point:\n%s", got)
	}
	comments := grade.JobReviewFeedback(grade.PRReview{URL: "u", Round: 1, Limit: 3})
	if !strings.HasPrefix(comments, "rotor: PR u has review comments (PR round 1/3).") {
		t.Errorf("comment-only round:\n%s", comments)
	}
}
