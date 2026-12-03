package hc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
)

func TestSendWhenReady(t *testing.T) {
	boom := errors.New("boom")
	for _, tt := range []struct {
		name string
		// setup prepares the fake and returns the terminal to send to.
		setup      func(t *testing.T, f *hctest.Fake) string
		want       hc.SendOutcome
		wantStatus string
		wantErr    error
	}{
		{name: "idle", want: hc.SendDelivered, wantStatus: hc.StatusIdle,
			setup: func(t *testing.T, f *hctest.Fake) string { return agent(t, f, &hc.Status{State: hc.StatusIdle}) }},
		{name: "done (idle, unseen)", want: hc.SendDelivered, wantStatus: hc.StatusDone,
			setup: func(t *testing.T, f *hctest.Fake) string { return agent(t, f, &hc.Status{State: hc.StatusDone}) }},
		{name: "working", want: hc.SendBusy, wantStatus: hc.StatusWorking,
			setup: func(t *testing.T, f *hctest.Fake) string { return agent(t, f, &hc.Status{State: hc.StatusWorking}) }},
		{name: "blocked", want: hc.SendBusy, wantStatus: hc.StatusBlocked,
			setup: func(t *testing.T, f *hctest.Fake) string {
				return agent(t, f, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedQuestion})
			}},
		{name: "booting (no status yet)", want: hc.SendBusy, wantStatus: "",
			setup: func(t *testing.T, f *hctest.Fake) string { return agent(t, f, nil) }},
		{name: "error", want: hc.SendBusy, wantStatus: hc.StatusError,
			setup: func(t *testing.T, f *hctest.Fake) string { return agent(t, f, &hc.Status{State: hc.StatusError}) }},
		{name: "not_found", want: hc.SendGone,
			setup: func(*testing.T, *hctest.Fake) string { return "t9" }},
		{name: "finished", want: hc.SendGone,
			setup: func(t *testing.T, f *hctest.Fake) string {
				addr := agent(t, f, &hc.Status{State: hc.StatusIdle})
				if err := f.Finish(addr, 0); err != nil {
					t.Fatal(err)
				}
				return addr
			}},
		{name: "core failure", wantErr: boom,
			setup: func(t *testing.T, f *hctest.Fake) string {
				addr := agent(t, f, &hc.Status{State: hc.StatusIdle})
				f.Fail("terminal.send", boom)
				return addr
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := hctest.New()
			addr := tt.setup(t, f)
			got, err := hc.SendWhenReady(t.Context(), f, hc.SendParams{Terminal: addr, Text: "carry on"})
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil) != (err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got.Outcome != tt.want || got.Status != tt.wantStatus {
				t.Errorf("result = %+v, want %s (%q)", got, tt.want, tt.wantStatus)
			}
			sent := f.Sent(addr)
			if delivered := len(sent) == 1 && sent[0] == "carry on"; delivered != (tt.want == hc.SendDelivered) || len(sent) > 1 {
				t.Errorf("sent = %q", sent)
			}
			// Every send is conditional except the one into a done terminal, which `if` can't name.
			for _, c := range f.CallsTo("terminal.send") {
				p := c.(hc.SendParams)
				if p.If != hc.StatusIdle && (p.If != "" || tt.wantStatus != hc.StatusDone) {
					t.Errorf("send with if %q", p.If)
				}
			}
		})
	}
}

// getHook runs a hook before each terminal.get, to change the fake between calls.
type getHook struct {
	*hctest.Fake
	before func()
}

func (g getHook) Get(ctx context.Context, target string) (hc.Terminal, error) {
	g.before()
	return g.Fake.Get(ctx, target)
}

// A terminal that went idle between the refused send and the status check gets one more
// conditional send.
func TestSendWhenReadyWentIdle(t *testing.T) {
	f := hctest.New()
	addr := agent(t, f, &hc.Status{State: hc.StatusWorking})
	api := getHook{f, func() { _ = f.SetStatus(addr, &hc.Status{State: hc.StatusIdle}) }}
	got, err := hc.SendWhenReady(t.Context(), api, hc.SendParams{Terminal: addr, Text: "x"})
	if err != nil || got.Outcome != hc.SendDelivered {
		t.Fatalf("got %+v, %v", got, err)
	}
	if sent := f.Sent(addr); len(sent) != 1 {
		t.Errorf("sent = %q", sent)
	}
}

// blockAfterGet blocks the terminal right after each terminal.get, to change the fake between the
// status check and the send that follows it.
type blockAfterGet struct {
	*hctest.Fake
	addr string
}

func (b blockAfterGet) Get(ctx context.Context, target string) (hc.Terminal, error) {
	t, err := b.Fake.Get(ctx, target)
	_ = b.SetStatus(b.addr, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission})
	return t, err
}

// A done terminal that blocks between the status check and the unconditional send is still
// refused by the core: busy, not typed into.
func TestSendWhenReadyBlockedAfterCheck(t *testing.T) {
	f := hctest.New()
	addr := agent(t, f, &hc.Status{State: hc.StatusDone})
	got, err := hc.SendWhenReady(t.Context(), blockAfterGet{f, addr}, hc.SendParams{Terminal: addr, Text: "x"})
	if err != nil || got.Outcome != hc.SendBusy || got.Status != hc.StatusBlocked {
		t.Fatalf("got %+v, %v", got, err)
	}
	if sent := f.Sent(addr); len(sent) != 0 {
		t.Errorf("sent = %q", sent)
	}
}

func TestSendOutcomeString(t *testing.T) {
	for r, want := range map[hc.ReadySend]string{
		{Outcome: hc.SendDelivered, Status: hc.StatusIdle}:                         "delivered",
		{Outcome: hc.SendBusy, Status: hc.StatusWorking}:                           "busy (working)",
		{Outcome: hc.SendBusy}:                                                     "busy (booting)",
		{Outcome: hc.SendGone}:                                                     "gone",
		{Outcome: hc.SendBusy, Status: hc.StatusBlocked, Kind: hc.BlockedQuestion}: "busy (blocked: question)",
	} {
		if got := r.String(); got != want {
			t.Errorf("%+v = %q, want %q", r, got, want)
		}
	}
}

// agent runs a terminal in f with status s (nil: never reported) and returns its address.
func agent(t *testing.T, f *hctest.Fake, s *hc.Status) string {
	t.Helper()
	term, err := f.Run(t.Context(), hc.RunParams{Argv: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	if s != nil {
		if err := f.SetStatus(term.Address, s); err != nil {
			t.Fatal(err)
		}
	}
	return term.Address
}

// A core that keeps refusing a terminal that looks ready: busy after two tries, no loop.
func TestSendWhenReadyRefusedTwice(t *testing.T) {
	f := hctest.New()
	addr := agent(t, f, &hc.Status{State: hc.StatusIdle})
	f.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindStatusMismatch, "working, not idle"))
	got, err := hc.SendWhenReady(t.Context(), f, hc.SendParams{Terminal: addr, Text: "x"})
	if err != nil || got.Outcome != hc.SendBusy || got.Status != hc.StatusIdle {
		t.Fatalf("got %+v, %v", got, err)
	}
	if n := len(f.CallsTo("terminal.send")); n != 2 {
		t.Errorf("sends = %d", n)
	}
	// The status check failing is an error, not busy.
	boom := errors.New("boom")
	f.Fail("terminal.get", boom)
	if _, err := hc.SendWhenReady(t.Context(), f, hc.SendParams{Terminal: addr, Text: "x"}); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}
