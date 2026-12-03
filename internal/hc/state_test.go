package hc_test

import (
	"testing"

	"github.com/Charg/rotor/internal/hc"
)

func TestLiveState(t *testing.T) {
	code := 3
	for name, tc := range map[string]struct {
		term hc.Terminal
		want hc.LiveState
		str  string
	}{
		"never reported": {
			term: hc.Terminal{State: hc.StateLive, Reported: false},
			want: hc.LiveState{Phase: hc.PhaseBooting}, str: "booting",
		},
		"status cleared after a report": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Turn: 1},
			want: hc.LiveState{Phase: hc.PhaseBooting, Turn: 1}, str: "booting",
		},
		"working": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Status: &hc.Status{State: "working", Msg: "editing x.go"}},
			want: hc.LiveState{Phase: hc.PhaseWorking, Msg: "editing x.go"}, str: "working",
		},
		"idle": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Status: &hc.Status{State: "idle"}, Turn: 4},
			want: hc.LiveState{Phase: hc.PhaseIdle, Turn: 4}, str: "idle",
		},
		"done is idle": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Status: &hc.Status{State: "done"}},
			want: hc.LiveState{Phase: hc.PhaseIdle}, str: "idle",
		},
		"blocked on a question": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Status: &hc.Status{State: "blocked", Kind: "question", Msg: "red or blue?"}},
			want: hc.LiveState{Phase: hc.PhaseBlocked, Kind: "question", Msg: "red or blue?"},
			str:  "blocked (question): red or blue?",
		},
		"blocked without kind": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Status: &hc.Status{State: "blocked"}},
			want: hc.LiveState{Phase: hc.PhaseBlocked}, str: "blocked",
		},
		"error": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Status: &hc.Status{State: "error", Msg: "rate limited"}},
			want: hc.LiveState{Phase: hc.PhaseError, Msg: "rate limited"}, str: "error",
		},
		"unknown word": {
			term: hc.Terminal{State: hc.StateLive, Reported: true, Status: &hc.Status{State: "dreaming"}},
			want: hc.LiveState{Phase: hc.PhaseUnknown, Msg: "dreaming"}, str: `unknown status "dreaming"`,
		},
		"exited with a code": {
			term: hc.Terminal{State: hc.StateFinished, Reported: true, ExitCode: &code, Reason: "exited", Turn: 2},
			want: hc.LiveState{Phase: hc.PhaseExited, ExitCode: &code, Reason: "exited", Turn: 2},
			str:  "exited 3 (exited)",
		},
		"killed": {
			term: hc.Terminal{State: hc.StateFinished, Reason: "killed"},
			want: hc.LiveState{Phase: hc.PhaseExited, Reason: "killed"}, str: "exited (killed)",
		},
		"finished wins over a stale status": {
			term: hc.Terminal{State: hc.StateFinished, Status: &hc.Status{State: "working"}, Reason: "holder_lost"},
			want: hc.LiveState{Phase: hc.PhaseExited, Reason: "holder_lost"}, str: "exited (holder_lost)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := tc.term.LiveState()
			if got.Phase != tc.want.Phase || got.Kind != tc.want.Kind || got.Msg != tc.want.Msg ||
				got.Reason != tc.want.Reason || got.Turn != tc.want.Turn ||
				(got.ExitCode == nil) != (tc.want.ExitCode == nil) ||
				got.ExitCode != nil && *got.ExitCode != *tc.want.ExitCode {
				t.Fatalf("LiveState = %+v, want %+v", got, tc.want)
			}
			if s := got.String(); s != tc.str {
				t.Errorf("String = %q, want %q", s, tc.str)
			}
		})
	}
}

func TestTrustPrompt(t *testing.T) {
	trust := hc.Terminal{State: hc.StateLive, Reported: true,
		Status: &hc.Status{State: "blocked", Kind: "permission", Msg: "trust this folder"}}
	if !trust.LiveState().TrustPrompt() {
		t.Fatal("trust dialog not recognised")
	}
	other := hc.Terminal{State: hc.StateLive, Reported: true,
		Status: &hc.Status{State: "blocked", Kind: "permission", Msg: "run rm -rf build?"}}
	if other.LiveState().TrustPrompt() {
		t.Fatal("another permission prompt taken for the trust dialog")
	}
}

func TestTerminalLabels(t *testing.T) {
	term := hc.Terminal{Labels: map[string]string{"rotor.project": "home", "rotor.role": "worker"}}
	if !term.HasLabels(map[string]string{"rotor.project": "home"}) || !term.HasLabels(nil) {
		t.Fatal("HasLabels missed a match")
	}
	if term.HasLabels(map[string]string{"rotor.project": "other"}) || term.HasLabels(map[string]string{"x": ""}) {
		t.Fatal("HasLabels matched a mismatch")
	}
}
