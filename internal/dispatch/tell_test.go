package dispatch_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/inbox"
)

// TellPending types one pointer at the waiting messages into an idle worker and delivers them; a
// busy or gone worker leaves them pending.
func TestTellPending(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	data := t.TempDir()
	box := inbox.Dir(data, 3)
	term, err := core.Run(ctx, hc.RunParams{Argv: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	addr := term.Address
	if err := core.SetStatus(addr, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	if n, told, err := dispatch.TellPending(ctx, core, data, 3, addr); n != 0 || told != "" || err != nil {
		t.Fatalf("empty inbox: %d %q %v", n, told, err)
	}
	a, _ := inbox.Write(box, "one")
	b, _ := inbox.Write(box, "two")

	if err := core.SetStatus(addr, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	if n, told, err := dispatch.TellPending(ctx, core, data, 3, addr); n != 0 || told != dispatch.Queued || err != nil {
		t.Fatalf("busy: %d %q %v", n, told, err)
	}
	if names, _ := inbox.Pending(box); len(names) != 2 {
		t.Errorf("busy: pending %v", names)
	}

	if err := core.SetStatus(addr, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	n, told, err := dispatch.TellPending(ctx, core, data, 3, addr)
	if n != 2 || told != dispatch.Typed || err != nil {
		t.Fatalf("idle: %d %q %v", n, told, err)
	}
	sent := core.Sent(addr)
	want := inbox.Note([]string{
		filepath.Join(box, inbox.DeliveredDir, filepath.Base(a)), filepath.Join(box, inbox.DeliveredDir, filepath.Base(b)),
	})
	if len(sent) != 1 || sent[0] != want {
		t.Errorf("sent %q, want %q", sent, want)
	}
	if names, _ := inbox.Pending(box); len(names) != 0 {
		t.Errorf("still pending: %v", names)
	}
	if n, _, _ := dispatch.TellPending(ctx, core, data, 3, addr); n != 0 || len(core.Sent(addr)) != 1 {
		t.Errorf("pointed twice")
	}

	_, _ = inbox.Write(box, "three")
	if err := core.Finish(addr, 0); err != nil {
		t.Fatal(err)
	}
	if n, told, err := dispatch.TellPending(ctx, core, data, 3, addr); n != 0 || told != dispatch.Gone || err != nil {
		t.Fatalf("gone: %d %q %v", n, told, err)
	}
	if names, _ := inbox.Pending(box); len(names) != 1 {
		t.Errorf("gone: pending %v", names)
	}
}

// Tell types into an idle agent, queues in the job's inbox for a working one (typing nothing), and
// reports a gone one.
func TestTell(t *testing.T) {
	ctx := t.Context()
	core := hctest.New()
	data := t.TempDir()
	box := inbox.Dir(data, 7)
	term, err := core.Run(ctx, hc.RunParams{Argv: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	addr := term.Address

	if err := core.SetStatus(addr, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	told, err := dispatch.Tell(ctx, core, data, 7, addr, "hello")
	if err != nil || told != dispatch.Typed || !told.Delivered() {
		t.Fatalf("idle: %q, %v", told, err)
	}
	if sent := core.Sent(addr); len(sent) != 1 || sent[0] != "hello" {
		t.Errorf("sent = %q", sent)
	}
	if names, _ := inbox.Pending(box); len(names) != 0 {
		t.Errorf("idle agent's message queued: %v", names)
	}

	if err := core.SetStatus(addr, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	told, err = dispatch.Tell(ctx, core, data, 7, addr, "stop that")
	if err != nil || told != dispatch.Queued || !told.Delivered() {
		t.Fatalf("working: %q, %v", told, err)
	}
	if sent := core.Sent(addr); len(sent) != 1 {
		t.Errorf("typed into a working agent: %q", sent)
	}
	names, _ := inbox.Pending(box)
	if len(names) != 1 {
		t.Fatalf("pending = %v", names)
	}
	if b, _ := os.ReadFile(filepath.Join(box, inbox.PendingDir, names[0])); string(b) != "stop that\n" {
		t.Errorf("queued %q", b)
	}

	if err := core.Finish(addr, 0); err != nil {
		t.Fatal(err)
	}
	told, err = dispatch.Tell(ctx, core, data, 7, addr, "anyone?")
	if err != nil || told != dispatch.Gone || told.Delivered() {
		t.Fatalf("gone: %q, %v", told, err)
	}
	if names, _ := inbox.Pending(box); len(names) != 1 {
		t.Errorf("gone agent's message queued: %v", names)
	}
	if told, err := dispatch.Tell(ctx, core, data, 7, "nope", "x"); err != nil || told != dispatch.Gone {
		t.Errorf("missing terminal: %q, %v", told, err)
	}
}
