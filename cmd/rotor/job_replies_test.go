package main

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/testutil"
)

// reviewRoundProject is workProject with job 00001's tickets done and its result written, bounced
// out of its first stay in merging by a PR round of reason; with review, the round's points are
// thread T1 and review R1.
func reviewRoundProject(t *testing.T, reason string) (repo, wt string) {
	t.Helper()
	repo, wt = workProject(t)
	for _, f := range []string{"01-a", "02-b"} {
		testutil.WriteFile(t, dataDir(t, repo), "jobs/one-00001/issues/"+f+".md", "---\nstatus: done\n---\n")
	}
	testutil.WriteFile(t, dataDir(t, repo), "state/results/00001.md", "result\n")
	for _, e := range []events.Event{
		{Ticket: "00001", From: "grading", To: "merging", Actor: "rotor"},
		{Ticket: "00001", From: "merging", To: "in-progress", Actor: "rotor", Detail: "PR round 1/3: PR https://github.com/o/r/pull/7 has changes requested"},
	} {
		if err := events.Append(dataDir(t, repo), e); err != nil {
			t.Fatal(err)
		}
	}
	rec := `{"round": 1, "reason": "conflict", "sent": true}`
	if reason == "review" {
		rec = `{"round": 1, "reason": "review", "sent": true, "reviews": ["R1"], "replies": {"round": 1,
			"points": [{"key": "T1", "thread": true, "author": "carol"}, {"key": "R1", "author": "carol"}],
			"message": "rotor: PR https://github.com/o/r/pull/7 has changes requested. ### a.go:3 (key T1)"}}`
	}
	testutil.WriteFile(t, dataDir(t, repo), "state/merge/00001-00.json", rec)
	t.Setenv(envJob, "00001")
	return repo, wt
}

func TestJobSubmitAfterReviewRound(t *testing.T) {
	repo, wt := reviewRoundProject(t, "review")
	for _, tc := range []struct{ name, replies, want string }{
		{"no replies file", "", "write a reply to each review point to"},
		{"unparseable", "{", "not a JSON list"},
		{"a point missing", `[{"key": "T1", "verdict": "fixed", "reply": "Fixed in abc1234."}]`, "no reply to review point R1"},
	} {
		if tc.replies != "" {
			testutil.WriteFile(t, dataDir(t, repo), "state/replies/00001.json", tc.replies)
		}
		if _, _, err := run(t, "-C", wt, "job", "submit"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	// Every point declined and no new commit: fine.
	testutil.WriteFile(t, dataDir(t, repo), "state/replies/00001.json", `[
		{"key": "T1", "verdict": "declined", "reply": "The name matches the flag's other uses."},
		{"key": "R1", "verdict": "declined", "reply": "Out of scope for this change."}]`)
	out, _, err := run(t, "-C", wt, "job", "submit")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "00001: in-progress → grading" {
		t.Errorf("out = %q", out)
	}
}

// A conflict round needs no replies.
func TestJobSubmitAfterConflictRound(t *testing.T) {
	_, wt := reviewRoundProject(t, "conflict")
	if _, _, err := run(t, "-C", wt, "job", "submit"); err != nil {
		t.Fatal(err)
	}
}

// A review round from an earlier stay in merging no longer asks for replies (a grading revision
// since, say, after the job went back to merging).
func TestJobSubmitAfterLaterMergingStay(t *testing.T) {
	repo, wt := reviewRoundProject(t, "review")
	for _, e := range []events.Event{
		{Ticket: "00001", From: "in-progress", To: "grading", Actor: "worker"},
		{Ticket: "00001", From: "grading", To: "merging", Actor: "rotor"},
		{Ticket: "00001", From: "merging", To: "in-progress", Actor: "rotor", Detail: "checks failed"},
	} {
		if err := events.Append(dataDir(t, repo), e); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := run(t, "-C", wt, "job", "submit"); err != nil {
		t.Fatal(err)
	}
}

// A worker dispatched after the bounce (the job failed and was retried from ready) never got the
// review message: submit's refusal hands it over, and replies let it submit.
func TestJobSubmitRedispatchedAfterReviewRound(t *testing.T) {
	repo, wt := reviewRoundProject(t, "review")
	for _, e := range []events.Event{
		{Ticket: "00001", From: "in-progress", To: "failed", Actor: "rotor"},
		{Ticket: "00001", From: "failed", To: "ready", Actor: "human"},
		{Ticket: "00001", From: "ready", To: "in-progress", Actor: "rotor"},
	} {
		if err := events.Append(dataDir(t, repo), e); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := run(t, "-C", wt, "job", "submit")
	if err == nil || !strings.Contains(err.Error(), "The review round's message follows.") || !strings.Contains(err.Error(), "(key T1)") {
		t.Fatalf("submit err = %v, want the review message", err)
	}
	testutil.WriteFile(t, dataDir(t, repo), "state/replies/00001.json", `[
		{"key": "T1", "verdict": "fixed", "reply": "Fixed in abc1234."},
		{"key": "R1", "verdict": "declined", "reply": "Out of scope."}]`)
	if _, _, err := run(t, "-C", wt, "job", "submit"); err != nil {
		t.Fatal(err)
	}
}
