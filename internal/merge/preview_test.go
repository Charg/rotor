package merge_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// withPreview turns [preview] on in cfg.
func withPreview(cfg config.Config) config.Config {
	cfg.Preview = config.Preview{Build: []string{"just apk-preview"}, Timeout: time.Minute}
	return cfg
}

// previewAt writes job 00001's preview record: its attempt at sha ended in outcome.
func previewAt(t *testing.T, cfg config.Config, sha string, outcome preview.Outcome, tail string) {
	t.Helper()
	if _, err := preview.Update(cfg.Data, id1, func(r *preview.Record) error {
		r.Attempt = &preview.Attempt{SHA: sha, Outcome: outcome, Tail: tail, Ran: outcome != preview.Skipped}
		if outcome == preview.Built {
			r.Built = sha
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Under pr, no PR opens until the preview at the branch head has built.
func TestPreviewGatesPR(t *testing.T) {
	cfg := withPreview(project(t, config.MergePR, ticket.Merging))
	withRemote(t, cfg.Root)
	tip := testutil.Git(t, cfg.Root, "rev-parse", branch)
	gh := &fakeGH{replies: map[string]ghReply{listCmd: {out: "[]"}, "pr create": {out: prURL + "\n"}}}
	for _, step := range []struct {
		name string
		set  func()
	}{
		{"no preview yet", func() {}},
		{"building", func() { previewAt(t, cfg, tip, preview.Building, "") }},
		{"built at an older head", func() { previewAt(t, cfg, "0ld", preview.Built, "") }},
	} {
		step.set()
		if detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil || detail != "" {
			t.Fatalf("%s: WatchMerge = %q, %v", step.name, detail, err)
		}
		if gh.called("pr create") != nil || gh.called("pr list") != nil {
			t.Fatalf("%s: the PR opened before the preview built", step.name)
		}
		if tk := status(t, cfg.Data); tk.PR != "" || tk.Status != ticket.Merging {
			t.Fatalf("%s: job pr %q status %s", step.name, tk.PR, tk.Status)
		}
	}
	previewAt(t, cfg, tip, preview.Built, "")
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if tk := status(t, cfg.Data); tk.PR != prURL {
		t.Fatalf("job pr %q after the preview built, want %s", tk.PR, prURL)
	}
}

// Under auto, auto-merge is enabled only once the preview at the head has built.
func TestPreviewGatesAutoMerge(t *testing.T) {
	cfg := withPreview(project(t, config.MergeAuto, ticket.Merging))
	withRemote(t, cfg.Root)
	tip := testutil.Git(t, cfg.Root, "rev-parse", branch)
	gh := &fakeGH{replies: map[string]ghReply{
		listCmd:                                  {out: "[]"},
		"pr create":                              {out: prURL + "\n"},
		viewRepo:                                 {out: `{"url":"https://github.com/o/r"}`},
		rulesCmd:                                 {out: withRules},
		"pr merge " + prURL + " --auto --squash": {},
	}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if gh.called("pr merge") != nil || gh.called("pr create") != nil {
		t.Fatal("auto-merge or the PR before the preview built")
	}
	previewAt(t, cfg, tip, preview.Built, "")
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if gh.called("pr merge") == nil {
		t.Fatal("no auto-merge once the preview built")
	}
}

// Under local, the accept notice goes out only once the preview at the head has built.
func TestPreviewGatesLocalNotice(t *testing.T) {
	cfg := withPreview(project(t, config.MergeLocal, ticket.Merging))
	tip := testutil.Git(t, cfg.Root, "rev-parse", branch)
	gh := &fakeGH{}
	if detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil || detail != "" {
		t.Fatalf("WatchMerge before the preview = %q, %v", detail, err)
	}
	previewAt(t, cfg, tip, preview.Built, "")
	detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1)
	if err != nil || !strings.Contains(detail, merge.AwaitingLocal) {
		t.Fatalf("WatchMerge once built = %q, %v; want the accept notice", detail, err)
	}
}

// With when not matching the job's diff, the head is skipped and the PR opens as before.
func TestPreviewSkippedOpensPR(t *testing.T) {
	cfg := withPreview(project(t, config.MergePR, ticket.Merging))
	withRemote(t, cfg.Root)
	previewAt(t, cfg, testutil.Git(t, cfg.Root, "rev-parse", branch), preview.Skipped, "no change matches when")
	gh := &fakeGH{replies: map[string]ghReply{listCmd: {out: "[]"}, "pr create": {out: prURL + "\n"}}}
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if tk := status(t, cfg.Data); tk.PR != prURL {
		t.Fatalf("job pr %q, want %s", tk.PR, prURL)
	}
}

// A failed preview build sends the job back to its worker with the tail, using one attempt, and
// only once.
func TestPreviewFailedBounces(t *testing.T) {
	core := hctest.New()
	w, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelRole: hc.RoleWorker}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(w.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	cfg := withPreview(project(t, config.MergePR, ticket.Merging, `worker: "`+w.Address+`"`))
	withRemote(t, cfg.Root)
	tip := testutil.Git(t, cfg.Root, "rev-parse", branch)
	previewAt(t, cfg, tip, preview.Failed, "\"just apk-preview\": exit status 1\nerror: R.java not found")
	gh := &fakeGH{}
	wt := &merge.Watcher{Config: cfg, Git: gitx.Git{}, GH: gh, Core: core}
	if _, err := wt.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	tk := status(t, cfg.Data)
	if tk.Status != ticket.InProgress || tk.Attempts != 1 || tk.PR != "" {
		t.Fatalf("job %s attempts %d pr %q, want in-progress after one attempt", tk.Status, tk.Attempts, tk.PR)
	}
	sent := core.Sent(w.Address)
	if len(sent) != 1 || !strings.Contains(sent[0], "R.java not found") || !strings.Contains(sent[0], "rotor job submit") ||
		!strings.Contains(sent[0], "attempt 1/3") {
		t.Fatalf("worker got %q", sent)
	}
	if ev := lastEvent(t, cfg.Data); ev.To != string(ticket.InProgress) || !strings.Contains(ev.Detail, "preview build of "+preview.Short(tip)+" failed, attempt 1/3") {
		t.Fatalf("event %+v", ev)
	}
	if rec, _ := preview.Load(cfg.Data, id1); rec.Gate(tip) != preview.GateWait || !rec.Attempt.Bounced {
		t.Fatalf("record after the bounce = %+v", rec.Attempt)
	}
	if gh.called("pr create") != nil {
		t.Fatal("opened a PR for a failed preview")
	}
}

// Past max_attempts a failed preview build fails the job.
func TestPreviewFailedAttemptsSpent(t *testing.T) {
	cfg := withPreview(project(t, config.MergeLocal, ticket.Merging, "attempts: 3"))
	previewAt(t, cfg, testutil.Git(t, cfg.Root, "rev-parse", branch), preview.Failed, "boom")
	if _, err := watcher(cfg, &fakeGH{}).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if tk := status(t, cfg.Data); tk.Status != ticket.Failed {
		t.Fatalf("job %s, want failed", tk.Status)
	}
	if ev := lastEvent(t, cfg.Data); !strings.Contains(ev.Detail, "after 3 attempts (max_attempts 3): boom") {
		t.Fatalf("event %+v", ev)
	}
}
