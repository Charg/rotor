package merge_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const fbranch = "rotor/00002-feat"

var fid2 = ticket.JobID(2)

// jobProject is a repository with job 00002 in status, its tickets 01 and 02 done, and its
// branch carrying one commit per ticket (Rotor-Ticket trailer), ahead of main.
func jobProject(t *testing.T, policy string, status ticket.Status, extra ...string) (config.Config, map[int]string) {
	t.Helper()
	cfg := project(t, policy, ticket.Done)
	repo := cfg.Root
	testutil.WriteFile(t, cfg.Data, "jobs/feat-00002/spec.md", "---\nstatus: "+string(status)+"\nbranch: "+fbranch+
		"\nattempts: 0\n"+strings.Join(extra, "\n")+"\n---\n# The feature\n")
	commits := map[int]string{}
	testutil.Git(t, repo, "branch", fbranch)
	testutil.Git(t, repo, "checkout", "-q", fbranch)
	for n, title := range []string{"One", "Two"} {
		testutil.WriteFile(t, cfg.Data, "jobs/feat-00002/issues/0"+string(rune('1'+n))+"-t.md",
			"---\ntitle: "+title+"\nstatus: done\n---\n")
		testutil.WriteFile(t, repo, "f"+title, title)
		testutil.Git(t, repo, "add", "f"+title)
		testutil.Git(t, repo, "commit", "-q", "-m", "feat: "+title+"\n\nRotor-Ticket: 00002/0"+string(rune('1'+n)))
		commits[n+1] = testutil.Git(t, repo, "rev-parse", "HEAD")
	}
	testutil.Git(t, repo, "checkout", "-q", "main")
	return cfg, commits
}

func jobOf(t *testing.T, root string) *job.Job {
	t.Helper()
	f, err := job.Find(root, 2)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestJobBody(t *testing.T) {
	f, err := job.Parse(3, "x", "/r/jobs/x-00003", "/r/jobs/x-00003/spec.md",
		[]byte("---\nstatus: merging\n---\n# Feature three\n"), []*ticket.Ticket{
			mustTicket(t, 3, 1, "First"), mustTicket(t, 3, 2, "Second"), mustTicket(t, 3, 3, "Third"),
		})
	if err != nil {
		t.Fatal(err)
	}
	got := merge.JobBody("## Summary\nAll done.\n", f, map[int][]string{1: {"aaa"}, 2: {"ccc", "bbb"}}, review.Report{Verdict: review.Approved})
	want := "## Summary\nAll done.\n\n---\nrotor job 00003: Feature three\n\nTickets:\n" +
		"- 00003/01: First - aaa\n" +
		"- 00003/02: Second - ccc, bbb\n" +
		"- 00003/03: Third (no commit)\n"
	if got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	if got := merge.JobBody("  ", f, nil, review.Report{}); !strings.HasPrefix(got, "(the worker left no result notes)\n") {
		t.Errorf("empty result: %q", got)
	}
}

func TestJobBodyReviewNotes(t *testing.T) {
	f, err := job.Parse(3, "x", "/r/jobs/x-00003", "/r/jobs/x-00003/spec.md",
		[]byte("---\nstatus: merging\n---\n# Feature three\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	rep := review.Report{Verdict: review.Approved, Findings: []review.Finding{
		{ID: "F1", Reviewer: "design", Severity: review.Advisory, Title: "Name it better", File: "x.go", Line: 4},
		{ID: "F2", Reviewer: "performance", Severity: review.Advisory, Title: "Quadratic loop", File: "y.go"},
		{ID: "F3", Reviewer: "correctness", Severity: review.Rejected, Title: "Style"},
		{ID: "F4", Reviewer: "correctness", Severity: review.PreExisting, Title: "Old leak"},
	}, Reviewers: []review.ReviewerStatus{
		{Name: "correctness", Status: review.Reported},
		{Name: "security", Status: review.Failed, Problem: "no findings written"},
	}}
	got := merge.JobBody("Done.", f, nil, rep)
	want := "Done.\n\n---\nrotor job 00003: Feature three\n\nTickets:\n\n## Review notes\n\n" +
		"- design: Name it better (x.go:4)\n" +
		"- performance: Quadratic loop (y.go)\n" +
		"- Reviewer security failed and did not review this change: no findings written\n"
	if got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	clean := merge.JobBody("Done.", f, nil, review.Report{Verdict: review.Approved, Findings: []review.Finding{rep.Findings[2]}})
	if strings.Contains(clean, "Review notes") {
		t.Errorf("body with nothing to note:\n%s", clean)
	}
}

// TestJobBodyTracker: the Tracker section lists Fixes per closes entry, then Refs per refs entry,
// after the tickets and before the review notes; none without refs.
func TestJobBodyTracker(t *testing.T) {
	f, err := job.Parse(3, "x", "/r/jobs/x-00003", "/r/jobs/x-00003/spec.md",
		[]byte("---\nstatus: merging\nrefs: [\"LIN-1\", \"https://x.example/9\"]\ncloses: [\"LIN-2\", \"https://x.example/3\"]\n---\n# Feature three\n"),
		[]*ticket.Ticket{mustTicket(t, 3, 1, "First")})
	if err != nil {
		t.Fatal(err)
	}
	rep := review.Report{Verdict: review.Approved, Findings: []review.Finding{
		{ID: "F1", Reviewer: "design", Severity: review.Advisory, Title: "Name it better"},
	}}
	got := merge.JobBody("Done.", f, map[int][]string{1: {"aaa"}}, rep)
	want := "Done.\n\n---\nrotor job 00003: Feature three\n\nTickets:\n- 00003/01: First - aaa\n\n" +
		"## Tracker\n\nFixes LIN-2\nFixes https://x.example/3\nRefs LIN-1\nRefs https://x.example/9\n\n" +
		"## Review notes\n\n- design: Name it better\n"
	if got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	f.Refs, f.Closes = nil, nil
	if got := merge.JobBody("Done.", f, nil, rep); strings.Contains(got, "Tracker") {
		t.Errorf("body without refs:\n%s", got)
	}
}

// TestJobBodyWaived: a waived report's blocking findings are listed as waived, with the reason.
func TestJobBodyWaived(t *testing.T) {
	f, err := job.Parse(3, "x", "/r/jobs/x-00003", "/r/jobs/x-00003/spec.md",
		[]byte("---\nstatus: merging\n---\n# Feature three\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	rep := review.Report{Verdict: review.ChangesRequested, Findings: []review.Finding{
		{ID: "B1", Reviewer: "correctness", Severity: review.Blocking, Title: "Off by one", File: "x.go", Line: 9},
		{ID: "B2", Severity: review.Blocking, Title: "No test"},
		{ID: "F1", Reviewer: "design", Severity: review.Advisory, Title: "Name it better"},
		{ID: "F2", Reviewer: "design", Severity: review.Rejected, Title: "Style"},
	}, Waived: &review.Waiver{Reason: "The loop is bounded\nby the caller."}}
	got := merge.JobBody("Done.", f, nil, rep)
	want := "Done.\n\n---\nrotor job 00003: Feature three\n\nTickets:\n\n## Review notes\n\n" +
		"- Code review was waived by a person: The loop is bounded by the caller.\n" +
		"- Waived blocking finding: correctness: Off by one (x.go:9)\n" +
		"- Waived blocking finding: No test\n" +
		"- design: Name it better\n"
	if got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	bare := merge.JobBody("Done.", f, nil, review.Report{Waived: &review.Waiver{Reason: "urgent"}})
	if !strings.HasSuffix(bare, "## Review notes\n\n- Code review was waived by a person: urgent\n") {
		t.Errorf("waived with no report:\n%s", bare)
	}
}

func mustTicket(t *testing.T, serial, n int, title string) *ticket.Ticket {
	t.Helper()
	tk, err := ticket.Parse(ticket.ID{Job: serial, Number: n}, "x", "t", "/t.md",
		[]byte("---\ntitle: "+title+"\nstatus: done\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// One PR per job: titled after the job, its body listing each ticket with its commit. Merged
// → the job is done.
func TestWatchReviewJobOpensPRThenMerged(t *testing.T) {
	cfg, commits := jobProject(t, config.MergePR, ticket.Merging)
	bare := withRemote(t, cfg.Root)
	testutil.WriteFile(t, cfg.Data, "state/results/00002.md", "## Summary\nBuilt the feature.\n")
	gh := &fakeGH{replies: map[string]ghReply{
		"pr list --head " + fbranch: {out: "[]"},
		"pr create":                 {out: prURL + "\n"},
	}}

	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), fid2); err != nil {
		t.Fatal(err)
	}
	if got, want := testutil.Git(t, bare, "rev-parse", fbranch), testutil.Git(t, cfg.Root, "rev-parse", fbranch); got != want {
		t.Fatalf("pushed %s = %s, want %s", fbranch, got, want)
	}
	create := gh.called("pr create")
	flag := func(name string) string {
		i := slices.Index(create, name)
		if i < 0 || i+1 >= len(create) {
			t.Fatalf("gh pr create without %s: %v", name, create)
		}
		return create[i+1]
	}
	if flag("--head") != fbranch || flag("--base") != "main" || flag("--title") != "feat(feat): The feature" {
		t.Fatalf("gh pr create %v", create)
	}
	body := flag("--body")
	for _, want := range []string{"Built the feature.", "rotor job 00002: The feature",
		"- 00002/01: One - " + commits[1], "- 00002/02: Two - " + commits[2]} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if f := jobOf(t, cfg.Data); f.PR != prURL || f.Status != ticket.Merging {
		t.Fatalf("feature pr %q status %s", f.PR, f.Status)
	}
	if ev := lastEvent(t, cfg.Data); ev.Ticket != "00002" || ev.Detail != "merge: PR "+prURL+" opened" {
		t.Fatalf("event %+v", ev)
	}

	gh.replies["pr view "+prURL] = ghReply{out: `{"state": "MERGED", "headRefOid": "x"}`}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), fid2); err != nil {
		t.Fatal(err)
	}
	if f := jobOf(t, cfg.Data); f.Status != ticket.Done {
		t.Fatalf("job %s, want done", f.Status)
	}
	if ev := lastEvent(t, cfg.Data); ev.From != "merging" || ev.To != "done" || ev.Detail != "PR merged: "+prURL {
		t.Fatalf("event %+v", ev)
	}
}

func TestWatchReviewJobClosedFails(t *testing.T) {
	cfg, _ := jobProject(t, config.MergePR, ticket.Merging, `pr: "`+prURL+`"`)
	withRemote(t, cfg.Root)
	gh := &fakeGH{replies: map[string]ghReply{"pr view " + prURL: {out: `{"state": "CLOSED", "headRefOid": "x"}`}}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), fid2); err != nil {
		t.Fatal(err)
	}
	if f := jobOf(t, cfg.Data); f.Status != ticket.Failed {
		t.Fatalf("job %s, want failed", f.Status)
	}
}

// Failing required checks send the job back to its worker, told to submit the job.
func TestWatchReviewJobChecksBounce(t *testing.T) {
	core := hctest.New()
	w, err := core.Run(t.Context(), hc.RunParams{})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := jobProject(t, config.MergePR, ticket.Merging, `pr: "`+prURL+`"`, `worker: "`+w.Address+`"`)
	withRemote(t, cfg.Root)
	if err := core.SetStatus(w.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	gh := &fakeGH{replies: map[string]ghReply{
		"pr view " + prURL:   {out: `{"state": "OPEN", "headRefOid": "h1"}`},
		"pr checks " + prURL: {out: `[{"name": "test", "bucket": "fail", "link": "https://x/checks", "completedAt": "2026-01-01T00:00:00Z"}]`},
		graphqlCmd:           {out: noReviews},
	}}
	wt := &merge.Watcher{Config: cfg, Git: gitx.Git{}, GH: gh, Core: core}
	if _, err := wt.WatchMerge(t.Context(), fid2); err != nil {
		t.Fatal(err)
	}
	f := jobOf(t, cfg.Data)
	if f.Status != ticket.InProgress || f.Attempts != 1 || f.PR != "" {
		t.Fatalf("job %s attempts %d pr %q", f.Status, f.Attempts, f.PR)
	}
	sent := core.Sent(w.Address)
	if len(sent) != 1 || !strings.Contains(sent[0], "rotor job submit") || !strings.Contains(sent[0], "test: https://x/checks") {
		t.Errorf("worker got %q", sent)
	}
}

// Under merge_policy local a job waits for a person, then merges.
func TestJobMergeLocal(t *testing.T) {
	cfg, commits := jobProject(t, config.MergeLocal, ticket.Merging)
	gh := &fakeGH{}
	detail, err := watcher(cfg, gh).WatchMerge(t.Context(), fid2)
	if err != nil || !strings.Contains(detail, merge.AwaitingLocal) || !strings.Contains(detail, "rotor job merge 00002") {
		t.Fatalf("WatchMerge = %q, %v", detail, err)
	}
	m, err := merge.PrepareLocal(t.Context(), gitx.Git{}, cfg, fid2)
	if err != nil || !m.FastForward || m.Branch != fbranch || m.Title != "The feature" {
		t.Fatalf("PrepareLocal = %+v, %v", m, err)
	}
	res, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, fid2, false)
	if err != nil {
		t.Fatal(err)
	}
	if head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); head != commits[2] || res.Commit != commits[2] {
		t.Fatalf("main at %s, want %s", head, commits[2])
	}
	if f := jobOf(t, cfg.Data); f.Status != ticket.Done {
		t.Fatalf("job %s, want done", f.Status)
	}
	if res.Event.Ticket != "00002" || res.Event.To != "done" {
		t.Errorf("event %+v", res.Event)
	}
}
