package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestGoldenEscalations(t *testing.T) {
	fake := hctest.New()
	mgmt, err := fake.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "rotor", hc.LabelRole: hc.RoleMgmt}})
	if err != nil {
		t.Fatal(err)
	}
	_ = fake.SetStatus(mgmt.Address, &hc.Status{State: hc.StatusWorking})
	m := newModel(fake, Options{Reconciling: true})
	t1 := tk(t, 1, 1, "rotor", "Ticket model", "ready", "", fmt.Sprintf(body, "01"))
	t2 := tk(t, 2, 1, "docs", "Write the README", "done", "", fmt.Sprintf(body, "01"))
	f := files(t1, t2)
	f.Jobs = map[int]*job.Job{
		1: spec(t, 1, "rotor", "Ticket model", "status: failed\n", t1),
		2: spec(t, 2, "docs", "Write the docs", "status: done\n", t2),
	}
	f.Escalations = []escalate.Pending{
		{Event: escalate.Failed, Subject: "00001", Queued: now.Add(-4 * time.Minute)},
		{Event: escalate.JobDone, Subject: "docs-00002", Queued: now.Add(-time.Minute)},
	}
	stream := fake.Subscribe(t.Context(), hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 12}, FilesMsg{Files: f})
	drain(t, m, stream)
	send(t, m, ReconcileMsg{Pass: reconcile.Pass{At: now.Add(-time.Second), Done: []reconcile.Outcome{
		{Kind: reconcile.Escalate, Reason: "job-done rotor-00003 delivered"},
	}}})
	out := m.Render()
	checkSize(t, out, 140, 12)
	golden(t, "escalations", out)

	// mgmt gone: the line says so.
	_ = fake.Finish(mgmt.Address, 0)
	drain(t, m, stream)
	if got := ansi.Strip(m.Render()); !strings.Contains(got, "no mgmt terminal") {
		t.Errorf("missing mgmt not shown:\n%s", got)
	}
	// Nothing waiting: no line.
	f.Escalations = nil
	send(t, m, FilesMsg{Files: f})
	if got := ansi.Strip(m.Render()); strings.Contains(got, "waiting for mgmt") {
		t.Errorf("escalation line with nothing waiting:\n%s", got)
	}
}

func TestLoadFilesEscalations(t *testing.T) {
	root := t.TempDir()
	if err := escalate.Append(root, escalate.Record{Key: "k", Event: escalate.Failed, Subject: "00001", State: escalate.Queued}); err != nil {
		t.Fatal(err)
	}
	f, err := LoadFiles(root)
	if err != nil || f.Err != nil {
		t.Fatal(err, f.Err)
	}
	if len(f.Escalations) != 1 || f.Escalations[0].Subject != "00001" {
		t.Errorf("escalations %+v", f.Escalations)
	}
}

// The board's reconciler escalates through the real relay: a failed job reaches an idle mgmt
// once, and the pass reports it.
func TestReconcilerEscalates(t *testing.T) {
	root, data := testutil.GitRepo(t), t.TempDir() // apart, so a state path built from Root fails
	testutil.WriteFile(t, data, "jobs/feat-00001/spec.md", "---\nstatus: failed\n---\n# Feat\n")
	testutil.WriteFile(t, data, "jobs/feat-00001/issues/01-a.md", "---\ntitle: A\nstatus: ready\n---\n")
	if err := events.Append(data, events.Event{Ticket: "00001", From: "in-progress", To: "failed", Actor: "rotor"}); err != nil {
		t.Fatal(err)
	}
	fake := hctest.New()
	mgmt, _ := fake.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RoleMgmt}})
	_ = fake.SetStatus(mgmt.Address, &hc.Status{State: hc.StatusIdle})
	cfg := config.Default(root)
	cfg.Data = data
	cfg.Project = "proj"
	r := NewReconciler(NewDispatcher(cfg, fake, nil))
	var got []reconcile.Outcome
	for range 2 {
		for _, o := range r.Pass(t.Context()).Done {
			if o.Kind == reconcile.Escalate {
				got = append(got, o)
			}
		}
	}
	if len(got) != 1 || got[0].ID != ticket.JobID(1) || got[0].Err != nil ||
		got[0].Reason != "failed 00001 delivered" {
		t.Errorf("escalations %+v", got)
	}
	if sent := fake.Sent(mgmt.Address); len(sent) != 1 {
		t.Errorf("sent %q", sent)
	}
}

// A bug's whole-unit verdict loads under the job's own ID; a feature's never does.
func TestLoadFilesUnitVerdict(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, "jobs/crash-00001/spec.md", "---\nstatus: grading\nkind: bug\n---\n# Crash\n")
	testutil.WriteFile(t, root, "jobs/feat-00002/spec.md", "---\nstatus: grading\n---\n# Feat\n")
	v := `{"verdict":"needs_revision","criteria":[{"text":"fails without the fix","met":false}],"feedback":"no"}`
	testutil.WriteFile(t, root, "state/verdicts/00001.json", v)
	testutil.WriteFile(t, root, "state/verdicts/00002.json", v)
	f, err := LoadFiles(root)
	if err != nil || f.Err != nil {
		t.Fatal(err, f.Err)
	}
	if got, ok := f.Verdicts[ticket.JobID(1)]; !ok || got.Verdict != "needs_revision" {
		t.Errorf("bug verdict = %+v, %v", got, ok)
	}
	if _, ok := f.Verdicts[ticket.JobID(2)]; ok {
		t.Error("a per-ticket feature got a whole-unit verdict")
	}
}
