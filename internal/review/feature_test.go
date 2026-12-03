package review_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const fbranch = "rotor/00002-feat"

var fid2 = ticket.FeatureID(2)

// featureProject is a repository with feature 00002 in status, its tickets 01 and 02 done, and its
// branch carrying one commit per ticket (Rotor-Ticket trailer), ahead of main.
func featureProject(t *testing.T, policy string, status ticket.Status, extra ...string) (config.Config, map[int]string) {
	t.Helper()
	cfg := project(t, policy, ticket.Done)
	repo := cfg.Root
	testutil.WriteFile(t, repo, ".scratch/feat-00002/spec.md", "---\nstatus: "+string(status)+"\nbranch: "+fbranch+
		"\nattempts: 0\n"+strings.Join(extra, "\n")+"\n---\n# The feature\n")
	commits := map[int]string{}
	testutil.Git(t, repo, "branch", fbranch)
	testutil.Git(t, repo, "checkout", "-q", fbranch)
	for n, title := range []string{"One", "Two"} {
		testutil.WriteFile(t, repo, ".scratch/feat-00002/issues/0"+string(rune('1'+n))+"-t.md",
			"---\ntitle: "+title+"\nstatus: done\n---\n")
		testutil.WriteFile(t, repo, "f"+title, title)
		testutil.Git(t, repo, "add", "f"+title)
		testutil.Git(t, repo, "commit", "-q", "-m", "feat: "+title+"\n\nRotor-Ticket: 00002/0"+string(rune('1'+n)))
		commits[n+1] = testutil.Git(t, repo, "rev-parse", "HEAD")
	}
	testutil.Git(t, repo, "checkout", "-q", "main")
	return cfg, commits
}

func featureOf(t *testing.T, root string) *feature.Feature {
	t.Helper()
	f, err := feature.Find(root, 2)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFeatureBody(t *testing.T) {
	f, err := feature.Parse(3, "x", "/r/.scratch/x-00003", "/r/.scratch/x-00003/spec.md",
		[]byte("---\nstatus: review\n---\n# Feature three\n"), []*ticket.Ticket{
			mustTicket(t, 3, 1, "First"), mustTicket(t, 3, 2, "Second"), mustTicket(t, 3, 3, "Third"),
		})
	if err != nil {
		t.Fatal(err)
	}
	got := review.FeatureBody("## Summary\nAll done.\n", f, map[int][]string{1: {"aaa"}, 2: {"ccc", "bbb"}})
	want := "## Summary\nAll done.\n\n---\nrotor feature 00003: Feature three\n\nTickets:\n" +
		"- 00003/01: First - aaa\n" +
		"- 00003/02: Second - ccc, bbb\n" +
		"- 00003/03: Third (no commit)\n"
	if got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	if got := review.FeatureBody("  ", f, nil); !strings.HasPrefix(got, "(the worker left no result notes)\n") {
		t.Errorf("empty result: %q", got)
	}
}

func mustTicket(t *testing.T, serial, n int, title string) *ticket.Ticket {
	t.Helper()
	tk, err := ticket.Parse(ticket.ID{Feature: serial, Number: n}, "x", "t", "/t.md",
		[]byte("---\ntitle: "+title+"\nstatus: done\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// One PR per feature: titled after the feature, its body listing each ticket with its commit. Merged
// → the feature is done.
func TestWatchReviewFeatureOpensPRThenMerged(t *testing.T) {
	cfg, commits := featureProject(t, config.MergePR, ticket.Review)
	bare := withRemote(t, cfg.Root)
	testutil.WriteFile(t, cfg.Root, ".rotor/results/00002.md", "## Summary\nBuilt the feature.\n")
	gh := &fakeGH{replies: map[string]ghReply{
		"pr list --head " + fbranch: {out: "[]"},
		"pr create":                 {out: prURL + "\n"},
	}}

	if _, err := watcher(cfg, gh).WatchReview(t.Context(), fid2); err != nil {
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
	if flag("--head") != fbranch || flag("--base") != "main" || flag("--title") != "The feature" {
		t.Fatalf("gh pr create %v", create)
	}
	body := flag("--body")
	for _, want := range []string{"Built the feature.", "rotor feature 00002: The feature",
		"- 00002/01: One - " + commits[1], "- 00002/02: Two - " + commits[2]} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if f := featureOf(t, cfg.Root); f.PR != prURL || f.Status != ticket.Review {
		t.Fatalf("feature pr %q status %s", f.PR, f.Status)
	}
	if ev := lastEvent(t, cfg.Root); ev.Ticket != "00002" || ev.Detail != "review: PR "+prURL+" opened" {
		t.Fatalf("event %+v", ev)
	}

	gh.replies["pr view "+prURL] = ghReply{out: `{"state": "MERGED", "headRefOid": "x"}`}
	if _, err := watcher(cfg, gh).WatchReview(t.Context(), fid2); err != nil {
		t.Fatal(err)
	}
	if f := featureOf(t, cfg.Root); f.Status != ticket.Done {
		t.Fatalf("feature %s, want done", f.Status)
	}
	if ev := lastEvent(t, cfg.Root); ev.From != "review" || ev.To != "done" || ev.Detail != "PR merged: "+prURL {
		t.Fatalf("event %+v", ev)
	}
}

func TestWatchReviewFeatureClosedFails(t *testing.T) {
	cfg, _ := featureProject(t, config.MergePR, ticket.Review, `pr: "`+prURL+`"`)
	withRemote(t, cfg.Root)
	gh := &fakeGH{replies: map[string]ghReply{"pr view " + prURL: {out: `{"state": "CLOSED", "headRefOid": "x"}`}}}
	if _, err := watcher(cfg, gh).WatchReview(t.Context(), fid2); err != nil {
		t.Fatal(err)
	}
	if f := featureOf(t, cfg.Root); f.Status != ticket.Failed {
		t.Fatalf("feature %s, want failed", f.Status)
	}
}

// Failing required checks send the feature back to its worker, told to submit the feature.
func TestWatchReviewFeatureChecksBounce(t *testing.T) {
	core := hctest.New()
	w, err := core.Run(t.Context(), hc.RunParams{})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := featureProject(t, config.MergePR, ticket.Review, `pr: "`+prURL+`"`, `worker: "`+w.Address+`"`)
	withRemote(t, cfg.Root)
	if err := core.SetStatus(w.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	gh := &fakeGH{replies: map[string]ghReply{
		"pr view " + prURL:   {out: `{"state": "OPEN", "headRefOid": "h1"}`},
		"pr checks " + prURL: {out: `[{"name": "test", "bucket": "fail", "link": "https://x/checks", "completedAt": "2026-01-01T00:00:00Z"}]`},
	}}
	wt := &review.Watcher{Config: cfg, Git: gitx.Git{}, GH: gh, Core: core}
	if _, err := wt.WatchReview(t.Context(), fid2); err != nil {
		t.Fatal(err)
	}
	f := featureOf(t, cfg.Root)
	if f.Status != ticket.InProgress || f.Attempts != 1 || f.PR != "" {
		t.Fatalf("feature %s attempts %d pr %q", f.Status, f.Attempts, f.PR)
	}
	sent := core.Sent(w.Address)
	if len(sent) != 1 || !strings.Contains(sent[0], "rotor feature submit") || !strings.Contains(sent[0], "test: https://x/checks") {
		t.Errorf("worker got %q", sent)
	}
}

// Under merge_policy local a feature waits for a person, then merges like a ticket.
func TestFeatureMergeLocal(t *testing.T) {
	cfg, commits := featureProject(t, config.MergeLocal, ticket.Review)
	gh := &fakeGH{}
	detail, err := watcher(cfg, gh).WatchReview(t.Context(), fid2)
	if err != nil || !strings.Contains(detail, review.AwaitingLocal) || !strings.Contains(detail, "rotor feature merge 00002") {
		t.Fatalf("WatchReview = %q, %v", detail, err)
	}
	m, err := review.PrepareLocal(t.Context(), gitx.Git{}, cfg, fid2)
	if err != nil || !m.FastForward || m.Branch != fbranch || m.Title != "The feature" {
		t.Fatalf("PrepareLocal = %+v, %v", m, err)
	}
	res, err := review.MergeLocal(t.Context(), gitx.Git{}, cfg, fid2, false)
	if err != nil {
		t.Fatal(err)
	}
	if head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); head != commits[2] || res.Commit != commits[2] {
		t.Fatalf("main at %s, want %s", head, commits[2])
	}
	if f := featureOf(t, cfg.Root); f.Status != ticket.Done {
		t.Fatalf("feature %s, want done", f.Status)
	}
	if res.Event.Ticket != "00002" || res.Event.To != "done" {
		t.Errorf("event %+v", res.Event)
	}
}
