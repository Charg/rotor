package merge_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const (
	prURL     = "https://github.com/o/r/pull/7"
	listCmd   = "pr list --head " + branch + " --state all --json url,state,headRefOid"
	rulesCmd  = "api --hostname github.com repos/{owner}/{repo}/rules/branches/main"
	viewRepo  = "repo view --json url"
	withRules = `[{"type": "required_status_checks", "parameters": {"required_status_checks": [{"context": "test"}]}}]`
)

func watcher(cfg config.Config, gh *fakeGH) *merge.Watcher {
	return &merge.Watcher{Config: cfg, Git: gitx.Git{}, GH: gh}
}

func TestWatchReviewOpensPR(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging)
	bare := withRemote(t, cfg.Root)
	testutil.WriteFile(t, cfg.Root, ".rotor/results/00001.md", "## Summary\nDid the thing.\n")
	gh := &fakeGH{replies: map[string]ghReply{
		listCmd:     {out: "[]"},
		"pr create": {out: "Creating pull request\n" + prURL + "\n"},
	}}

	detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1)
	if err != nil || detail != "" {
		t.Fatalf("WatchMerge = %q, %v", detail, err)
	}
	if got, want := testutil.Git(t, bare, "rev-parse", branch), testutil.Git(t, cfg.Root, "rev-parse", branch); got != want {
		t.Fatalf("pushed %s = %s, want %s", branch, got, want)
	}
	create := gh.called("pr create")
	if create == nil {
		t.Fatal("no gh pr create")
	}
	flag := func(name string) string {
		i := slices.Index(create, name)
		if i < 0 || i+1 >= len(create) {
			t.Fatalf("gh pr create without %s: %v", name, create)
		}
		return create[i+1]
	}
	if flag("--head") != branch || flag("--base") != "main" || flag("--title") != "feat(feat): Do the thing" {
		t.Fatalf("gh pr create %v", create)
	}
	if body := flag("--body"); !strings.Contains(body, "Did the thing.") || !strings.Contains(body, "rotor job 00001: Do the thing") {
		t.Fatalf("body %q", body)
	}
	if gh.called("pr merge") != nil {
		t.Fatal("pr policy enabled auto-merge")
	}
	tk := status(t, cfg.Root)
	if tk.PR != prURL || tk.Status != ticket.Merging {
		t.Fatalf("feature pr %q status %s", tk.PR, tk.Status)
	}
	if ev := lastEvent(t, cfg.Root); ev.Detail != "merge: PR "+prURL+" opened" || ev.Actor != string(ticket.Rotor) {
		t.Fatalf("event %+v", ev)
	}
}

func TestWatchReviewAdoptsOpenPR(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging)
	withRemote(t, cfg.Root)
	gh := &fakeGH{replies: map[string]ghReply{
		listCmd: {out: `[{"url": "https://github.com/o/r/pull/3", "state": "CLOSED", "headRefOid": "x"},
			{"url": "` + prURL + `", "state": "OPEN", "headRefOid": "y"}]`},
	}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if gh.called("pr create") != nil {
		t.Fatal("opened a second PR")
	}
	if tk := status(t, cfg.Root); tk.PR != prURL {
		t.Fatalf("feature pr %q, want the open one", tk.PR)
	}
	if ev := lastEvent(t, cfg.Root); !strings.Contains(ev.Detail, "adopted") {
		t.Fatalf("event %+v", ev)
	}
}

func TestWatchReviewIgnoresClosedPR(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging)
	withRemote(t, cfg.Root)
	gh := &fakeGH{replies: map[string]ghReply{
		listCmd:     {out: `[{"url": "https://github.com/o/r/pull/3", "state": "CLOSED", "headRefOid": "x"}]`},
		"pr create": {out: prURL + "\n"},
	}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if tk := status(t, cfg.Root); tk.PR != prURL {
		t.Fatalf("feature pr %q, want a new PR", tk.PR)
	}
}

func TestWatchReviewAutoMerge(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rules   ghReply
		enabled bool
		detail  string
	}{
		{"safe", ghReply{out: withRules}, true, "auto-merge enabled"},
		{"no required checks", ghReply{out: "[]"}, false, "auto-merge not enabled (main has no required status checks"},
		{"rules unreadable", ghReply{err: errors.New("HTTP 404")}, false, "auto-merge not enabled (can't read main's rules"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := project(t, config.MergeAuto, ticket.Merging)
			withRemote(t, cfg.Root)
			gh := &fakeGH{replies: map[string]ghReply{
				listCmd:                                  {out: "[]"},
				"pr create":                              {out: prURL + "\n"},
				viewRepo:                                 {out: `{"url":"https://github.com/o/r"}`},
				rulesCmd:                                 tc.rules,
				"pr merge " + prURL + " --auto --squash": {},
			}}
			if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
				t.Fatal(err)
			}
			merge := gh.called("pr merge")
			if got := merge != nil; got != tc.enabled {
				t.Fatalf("gh pr merge called %v, want %v", got, tc.enabled)
			}
			if want := []string{"--subject", "feat(feat): Do the thing (#7)"}; merge != nil && !slices.Equal(merge[len(merge)-2:], want) {
				t.Fatalf("gh pr merge %v, want it to end %v", merge, want)
			}
			if ev := lastEvent(t, cfg.Root); !strings.Contains(ev.Detail, tc.detail) {
				t.Fatalf("event %q, want %q", ev.Detail, tc.detail)
			}
			if tk := status(t, cfg.Root); tk.PR != prURL {
				t.Fatalf("feature pr %q", tk.PR)
			}
		})
	}
}

func TestWatchReviewPolls(t *testing.T) {
	for _, tc := range []struct {
		state  string
		want   ticket.Status
		detail string
	}{
		{"OPEN", ticket.Merging, ""},
		{"MERGED", ticket.Done, "PR merged: " + prURL},
		{"CLOSED", ticket.Failed, "PR closed without merging: " + prURL},
	} {
		t.Run(tc.state, func(t *testing.T) {
			cfg := project(t, config.MergePR, ticket.Merging, `pr: "`+prURL+`"`)
			withRemote(t, cfg.Root)
			gh := &fakeGH{replies: map[string]ghReply{
				"pr view " + prURL + " --json state": {out: `{"state": "` + tc.state + `"}`},
				"pr checks " + prURL:                 {out: "[]"},
				graphqlCmd:                           {out: noReviews},
			}}
			if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
				t.Fatal(err)
			}
			if s := status(t, cfg.Root).Status; s != tc.want {
				t.Fatalf("status %s, want %s", s, tc.want)
			}
			if gh.called("pr create") != nil || gh.called("pr list") != nil {
				t.Fatal("touched the PR again after recording it")
			}
			if tc.detail != "" {
				if ev := lastEvent(t, cfg.Root); ev.Detail != tc.detail || ev.Actor != string(ticket.Rotor) {
					t.Fatalf("event %+v", ev)
				}
			}
		})
	}
}

func TestWatchReviewGHFailure(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging, `pr: "`+prURL+`"`)
	withRemote(t, cfg.Root)
	gh := &fakeGH{replies: map[string]ghReply{"pr view": {err: errors.New("gh: network down")}}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("WatchMerge = %v", err)
	}
	if s := status(t, cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s", s)
	}
}

func TestWatchReviewLocalNotifiesOnce(t *testing.T) {
	for _, policy := range []string{config.MergeLocal, config.MergePR} {
		t.Run(policy, func(t *testing.T) {
			cfg := project(t, policy, ticket.Merging)
			gh := &fakeGH{}
			w := watcher(cfg, gh)
			detail, err := w.WatchMerge(t.Context(), id1)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(detail, merge.AwaitingLocal) || !strings.Contains(detail, "rotor job merge 00001") {
				t.Fatalf("detail %q", detail)
			}
			if fallback := strings.Contains(detail, "falling back to local"); fallback != (policy != config.MergeLocal) {
				t.Fatalf("detail %q: fallback warning %v for %s", detail, fallback, policy)
			}
			// The reconciler logs it; after that it stays quiet.
			if err := events.Append(cfg.Root, events.Event{Ticket: id1.String(), Actor: "rotor", Detail: "merge: " + detail}); err != nil {
				t.Fatal(err)
			}
			if detail, err := w.WatchMerge(t.Context(), id1); err != nil || detail != "" {
				t.Fatalf("second WatchMerge = %q, %v; want quiet", detail, err)
			}
			if len(gh.calls) != 0 {
				t.Fatalf("local policy ran gh: %v", gh.calls)
			}
			// Back in merging after another round: notified again.
			if err := events.Append(cfg.Root, events.Event{Ticket: id1.String(), From: "grading", To: "merging", Actor: "rotor"}); err != nil {
				t.Fatal(err)
			}
			if detail, _ := w.WatchMerge(t.Context(), id1); detail == "" {
				t.Fatal("not notified after going back to review")
			}
		})
	}
}

func TestWatchReviewBodyWithoutResult(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging)
	withRemote(t, cfg.Root)
	gh := &fakeGH{replies: map[string]ghReply{listCmd: {out: "[]"}, "pr create": {out: prURL + "\n"}}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	create := gh.called("pr create")
	i := slices.Index(create, "--body")
	if i < 0 || i+1 >= len(create) {
		t.Fatalf("gh pr create without --body: %v", create)
	}
	if body := create[i+1]; !strings.Contains(body, "no result notes") || !strings.Contains(body, "Do the thing") {
		t.Fatalf("body %q", body)
	}
}

func TestWatchReviewRejectsTicket(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging)
	gh := &fakeGH{}
	_, err := watcher(cfg, gh).WatchMerge(t.Context(), ticket.ID{Job: 1, Number: 1})
	if err == nil || !strings.Contains(err.Error(), "00001/01 is a ticket") {
		t.Fatalf("WatchMerge = %v, want a ticket refusal", err)
	}
	if len(gh.calls) != 0 {
		t.Fatalf("ran gh for a ticket: %v", gh.calls)
	}
}

func TestWatchReviewRejectsSpike(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging, "kind: spike")
	gh := &fakeGH{}
	_, err := watcher(cfg, gh).WatchMerge(t.Context(), id1)
	if err == nil || !strings.Contains(err.Error(), "is a spike") {
		t.Fatalf("WatchMerge = %v, want a spike refusal", err)
	}
	if len(gh.calls) != 0 {
		t.Fatalf("ran gh for a spike: %v", gh.calls)
	}
}

func TestWatchReviewPRTitleFollowsSpecType(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging, "type: fix", "breaking: true")
	withRemote(t, cfg.Root)
	gh := &fakeGH{replies: map[string]ghReply{
		listCmd:     {out: "[]"},
		"pr create": {out: prURL + "\n"},
	}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	create := gh.called("pr create")
	if i := slices.Index(create, "--title"); i < 0 || create[i+1] != "fix!(feat): Do the thing" {
		t.Fatalf("gh pr create %v", create)
	}
}
