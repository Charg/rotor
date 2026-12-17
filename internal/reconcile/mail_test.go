package reconcile_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// Mail waiting for a worker that is now idle is typed as one pointer, once, and delivered; a busy
// worker's mail is left to its hooks.
func TestPassPointsIdleWorkerAtMail(t *testing.T) {
	root := t.TempDir()
	core := hctest.New()
	w, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(w.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	writeJob(t, root, 1, ticket.InProgress, "worker: "+w.Address)
	box := inbox.Dir(root, 1)
	if _, err := inbox.Write(box, "Stop and rebase."); err != nil {
		t.Fatal(err)
	}
	fx := &fakeEffects{}
	pass := func() {
		t.Helper()
		r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: core, Effects: fx, Git: worktrees{root}}
		for _, o := range r.Pass(t.Context()).Done {
			if o.Err != nil {
				t.Errorf("%s: %v", o.Kind, o.Err)
			}
		}
	}

	pass()
	if sent := core.Sent(w.Address); len(sent) != 0 {
		t.Fatalf("typed into a working worker: %q", sent)
	}
	if names, _ := inbox.Pending(box); len(names) != 1 {
		t.Fatalf("busy: pending %v", names)
	}

	if err := core.SetStatus(w.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	pass()
	sent := core.Sent(w.Address)
	if len(sent) != 1 || !strings.HasPrefix(sent[0], inbox.NotePrefix) || strings.Contains(sent[0], "rebase") {
		t.Fatalf("sent %q", sent)
	}
	if names, _ := inbox.Pending(box); len(names) != 0 {
		t.Errorf("still pending: %v", names)
	}
	if names, _ := inbox.Delivered(box); len(names) != 1 || !strings.Contains(sent[0], names[0]) {
		t.Errorf("delivered %v, pointer %q", names, sent[0])
	}
	evs, _ := events.Read(root)
	if len(evs) == 0 || evs[len(evs)-1].Detail != reconcile.MailDetail(w.Address, 1) {
		t.Errorf("events %+v", evs)
	}

	pass()
	if sent := core.Sent(w.Address); len(sent) != 1 {
		t.Errorf("pointed twice: %q", sent)
	}
	if got := fx.Calls(); len(got) != 0 {
		t.Errorf("calls = %q", got)
	}
}
