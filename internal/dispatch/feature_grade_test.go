package dispatch_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// Revision feedback its dead worker never got goes into the next feature worker's first prompt,
// once.
func TestRedispatchFeatureHandsOverFeedback(t *testing.T) {
	e := newFeatureEnv(t)
	first, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	e.must(ticket.SaveFeedback(e.root, feat1, "rotor: revision attempt 1/3.\n\n## 00001/02: Wire up\n\nfix it"))
	e.must(e.core.Finish(first.Terminal, 1))

	res, err := e.d.RedispatchFeature(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 ||
		!strings.Contains(sent[0], dispatch.LostFeedbackNote+"\n\nrotor: revision attempt 1/3.\n\n## 00001/02: Wire up\n\nfix it") {
		t.Errorf("first prompt = %q", sent)
	}
	if fb, _ := ticket.PendingFeedback(e.root, feat1); fb != "" {
		t.Errorf("feedback still waiting: %q", fb)
	}
	if to, _ := ticket.SendingTo(ticket.FeedbackPath(e.root, feat1)); to != "" {
		t.Errorf("feedback still marked for %s", to)
	}
}

// A fresh dispatch drops feedback left from an earlier run of the feature.
func TestDispatchFeatureDropsStaleFeedback(t *testing.T) {
	e := newFeatureEnv(t)
	e.must(ticket.SaveFeedback(e.root, feat1, "old feedback"))
	res, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || strings.Contains(sent[0], "old feedback") {
		t.Errorf("first prompt = %q", sent)
	}
	if fb, _ := ticket.PendingFeedback(e.root, feat1); fb != "" {
		t.Errorf("stale feedback kept: %q", fb)
	}
}

// Reaping a feature removes its worker and its tickets' graders, their tabs, its worktree and its
// branch. Reaping one of its tickets leaves the feature's graders alone.
func TestReapFeature(t *testing.T) {
	e := newFeatureEnv(t)
	res, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleGrader, hc.LabelFeature: "00001", hc.LabelTicket: "00001/02",
	}})
	e.must(err)
	other, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelFeature: "00002",
	}})
	e.must(err)

	if _, err := e.d.Reap(t.Context(), feat1, false); err == nil || !strings.Contains(err.Error(), "feature 00001 is in-progress") {
		t.Fatalf("reap of an in-progress feature without force: %v", err)
	}
	// A ticket of the feature: nothing of the feature's is its to reap.
	testutil.WriteFile(t, e.root, ".scratch/rotor-00001/issues/02-wire-up.md", "---\ntitle: Wire up\nstatus: done\n---\n")
	got, err := e.d.Reap(t.Context(), ticket.ID{Feature: 1, Number: 2}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Terminals) != 0 {
		t.Fatalf("ticket reap removed %q", got.Terminals)
	}

	if _, _, err := feature.Transition(e.root, feature.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	got, err = e.d.Reap(t.Context(), feat1, false)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got.Terminals)
	want := []string{g.Address, res.Terminal}
	slices.Sort(want)
	if !slices.Equal(got.Terminals, want) || got.Worktree != res.Worktree || got.Branch != res.Branch {
		t.Errorf("reap = %+v, want terminals %q, worktree %s, branch %s", got, want, res.Worktree, res.Branch)
	}
	if res.TabID != "" && !slices.Contains(got.Tabs, res.TabID) {
		t.Errorf("tabs = %q, want %s", got.Tabs, res.TabID)
	}
	if _, err := os.Stat(res.Worktree); !os.IsNotExist(err) {
		t.Errorf("worktree left: %v", err)
	}
	if _, err := e.core.Get(t.Context(), other.Address); err != nil {
		t.Errorf("another feature's worker was reaped: %v", err)
	}
	if rec, _ := dispatch.LoadRecord(e.root, feat1); rec.Terminal != "" {
		t.Errorf("record left: %+v", rec)
	}
}
