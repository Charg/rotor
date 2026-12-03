package action

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// askingFeature is feature 00005's ID for its waiting answer.
var askingFeature = ticket.FeatureID(5)

// featureAsking writes feature 00005, in progress with worker (none if ""), and has its worker ask
// question on ticket n (the spec if 0).
func featureAsking(t *testing.T, worker string, n int) string {
	t.Helper()
	root := t.TempDir()
	w := ""
	if worker != "" {
		w = "worker: " + worker + "\n"
	}
	testutil.WriteFile(t, root, ".scratch/five-00005/spec.md", "---\nstatus: in-progress\n"+w+"---\n# Five\n\nBody.\n")
	testutil.WriteFile(t, root, ".scratch/five-00005/issues/01-a.md", "---\ntitle: A\nstatus: done\n---\n\nBody.\n")
	testutil.WriteFile(t, root, ".scratch/five-00005/issues/02-b.md", "---\ntitle: B\nstatus: ready\n---\n\nBody.\n")
	if _, err := feature.Ask(root, 5, n, "Which lock?"); err != nil {
		t.Fatal(err)
	}
	return root
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAnswerFeatureRelay(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T, core *hctest.Fake) string
		wantSent    bool
		wantWaiting string
	}{
		{name: "idle worker gets it", wantSent: true,
			setup: func(t *testing.T, c *hctest.Fake) string { return worker(t, c, hc.StatusIdle) }},
		{name: "busy worker", wantWaiting: "worker t1 is busy",
			setup: func(t *testing.T, c *hctest.Fake) string { return worker(t, c, hc.StatusWorking) }},
		{name: "worker gone", wantWaiting: "worker t9 is gone",
			setup: func(*testing.T, *hctest.Fake) string { return "t9" }},
		{name: "no worker recorded", wantWaiting: "the feature has no worker",
			setup: func(*testing.T, *hctest.Fake) string { return "" }},
	}
	for _, tt := range tests {
		for _, n := range []int{0, 2} {
			name := tt.name + "/spec"
			if n != 0 {
				name = tt.name + "/ticket"
			}
			t.Run(name, func(t *testing.T) {
				core := hctest.New()
				addr := tt.setup(t, core)
				root := featureAsking(t, addr, n)

				res, err := AnswerFeature(t.Context(), root, core, ticket.Human, 5, "  Use flock.\n")
				if err != nil {
					t.Fatal(err)
				}
				f, err := feature.Find(root, 5)
				if err != nil {
					t.Fatal(err)
				}
				answered := "## Question\n\nWhich lock?\n\n## Answer\n\nUse flock.\n"
				spec, tk := fileText(t, f.Path), fileText(t, f.Ticket(2).Path)
				if f.Status != ticket.InProgress ||
					(n == 0 && (!strings.HasSuffix(spec, answered) || strings.Contains(tk, "## Answer"))) ||
					(n == 2 && (!strings.HasSuffix(tk, answered) || strings.Contains(spec, "## Answer"))) {
					t.Errorf("feature %s\nspec:\n%s\nticket:\n%s", f.Status, spec, tk)
				}
				sent := core.Sent(addr)
				if tt.wantSent {
					if !res.Delivered || len(sent) != 1 || sent[0] != FeatureRelayMessage(5, "Use flock.") {
						t.Errorf("result %+v, sent %q", res, sent)
					}
					assertNotWaiting(t, root, askingFeature)
				} else {
					if res.Delivered || res.Waiting != tt.wantWaiting || len(sent) != 0 {
						t.Errorf("result %+v, sent %q; want waiting %q", res, sent, tt.wantWaiting)
					}
					if p := pending(t, root, askingFeature); p != "Use flock." {
						t.Errorf("waiting answer = %q", p)
					}
				}
				evs := readEvents(t, root)
				if len(evs) != 3 || evs[1].Ticket != "00005" || evs[1].To != "in-progress" || evs[1].Actor != "human" ||
					evs[2].Detail != res.String() {
					t.Errorf("events %+v", evs)
				}
			})
		}
	}
}

func TestAnswerFeatureRejected(t *testing.T) {
	core := hctest.New()
	addr := worker(t, core, hc.StatusIdle)
	root := featureAsking(t, addr, 0)
	if _, err := AnswerFeature(t.Context(), root, core, ticket.Human, 5, " "); !errors.Is(err, ErrEmptyAnswer) {
		t.Errorf("empty: %v", err)
	}
	if _, err := AnswerFeature(t.Context(), root, core, ticket.Worker, 5, "yes"); err == nil {
		t.Error("a worker answered its own question")
	}
	if _, err := AnswerFeature(t.Context(), root, core, ticket.Human, 5, "yes"); err != nil {
		t.Fatal(err)
	}
	if _, err := AnswerFeature(t.Context(), root, core, ticket.Human, 5, "again"); err == nil ||
		err.Error() != "feature 00005 is in-progress, not needs-input" {
		t.Errorf("answered twice: %v", err)
	}
	if sent := core.Sent(addr); len(sent) != 1 {
		t.Errorf("sent %q", sent)
	}
}

// A busy worker gets the answer from the reconciler once it is idle; a gone one's answer waits for
// the next worker.
func TestDeliverFeatureAnswers(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusWorking)
	root := featureAsking(t, addr, 2)
	if _, err := AnswerFeature(ctx, root, core, ticket.Human, 5, "First."); err != nil {
		t.Fatal(err)
	}
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("busy: %+v", got)
	}
	_ = core.Finish(addr, 0)
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("gone: %+v", got)
	}
	if pending(t, root, askingFeature) != "First." {
		t.Fatal("answer no longer waiting")
	}
	fresh := worker(t, core, hc.StatusIdle)
	if _, _, err := feature.Update(root, 5, ticket.InProgress, ticket.Rotor, "redispatch", func(f *feature.Feature) error {
		f.SetWorker(fresh)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := DeliverAnswers(ctx, root, core)
	if len(got) != 1 || got[0].ID != askingFeature || got[0].Err != nil || got[0].Detail != "answer relayed to worker "+fresh {
		t.Fatalf("idle: %+v", got)
	}
	if sent := core.Sent(fresh); len(sent) != 1 || sent[0] != FeatureRelayMessage(5, "First.") {
		t.Errorf("sent %q", sent)
	}
	assertNotWaiting(t, root, askingFeature)
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("second pass: %+v", got)
	}
}

// A waiting answer for a feature that has moved on is dropped.
func TestDeliverFeatureAnswersDropsStale(t *testing.T) {
	core := hctest.New()
	addr := worker(t, core, hc.StatusWorking)
	root := featureAsking(t, addr, 0)
	if _, err := AnswerFeature(t.Context(), root, core, ticket.Human, 5, "Late."); err != nil {
		t.Fatal(err)
	}
	if _, _, err := feature.Transition(root, feature.Request{Serial: 5, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	got := DeliverAnswers(t.Context(), root, core)
	if len(got) != 1 || got[0].Detail != "waiting answer dropped: the feature is failed" || got[0].Err != nil {
		t.Fatalf("%+v", got)
	}
	assertNotWaiting(t, root, askingFeature)
}

// Rotor dies after relaying a feature's answer and before clearing it: a restart's reconciler pass
// doesn't send it again.
func TestAnswerFeatureCrashAfterSendRelaysOnce(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	addr := worker(t, core, hc.StatusIdle)
	root := featureAsking(t, addr, 0)

	crashAfterSend(core)
	crash(t, func() { _, _ = AnswerFeature(ctx, root, core, ticket.Human, 5, "Use flock.") })
	core.After("terminal.send", nil)

	got := DeliverAnswers(ctx, root, core)
	if len(got) != 1 || got[0].Err != nil || got[0].Detail != "answer already relayed to worker "+addr {
		t.Errorf("restart: %+v", got)
	}
	if sent := core.Sent(addr); len(sent) != 1 {
		t.Errorf("sent %q", sent)
	}
	assertNotWaiting(t, root, askingFeature)
	if got := DeliverAnswers(ctx, root, core); len(got) != 0 {
		t.Errorf("third pass: %+v", got)
	}
}
