package hc

import "fmt"

// Phase is rotor's coarse view of what a terminal's agent is doing.
type Phase string

// Phases.
const (
	// PhaseBooting: live, but no status to go on yet (the program never reported, or its status was
	// just cleared, e.g. between the trust dialog and the first prompt).
	PhaseBooting Phase = "booting"
	PhaseWorking Phase = "working"
	// PhaseIdle covers both idle and done (done = finished while nobody was looking).
	PhaseIdle Phase = "idle"
	// PhaseBlocked: a person is needed. LiveState.Kind and Msg say why.
	PhaseBlocked Phase = "blocked"
	PhaseError   Phase = "error"
	// PhaseExited: the program has finished. LiveState.ExitCode and Reason say how.
	PhaseExited Phase = "exited"
	// PhaseUnknown: a status word this version of rotor doesn't know. LiveState.Msg holds it.
	PhaseUnknown Phase = "unknown"
)

// LiveState is a terminal's state as rotor shows and reasons about it.
type LiveState struct {
	Phase Phase
	// Kind is the blocked kind (permission, question, auth), when the program said.
	Kind string
	// Msg is the program's message: what it's doing, or what it's asking.
	Msg string
	// ExitCode is set for an exited program that ended with a code.
	ExitCode *int
	// Reason is why an exited program ended (exited, killed, holder_lost, ...).
	Reason string
	// Turn goes up each time the agent leaves working; use it to tell a finished turn from a stale
	// idle.
	Turn uint64
}

// LiveState maps the core's facts about t to rotor's live state.
func (t Terminal) LiveState() LiveState {
	ls := LiveState{Turn: t.Turn}
	if t.State == StateFinished {
		ls.Phase, ls.ExitCode, ls.Reason = PhaseExited, t.ExitCode, t.Reason
		return ls
	}
	if t.Status == nil {
		ls.Phase = PhaseBooting
		return ls
	}
	ls.Msg = t.Status.Msg
	switch t.Status.State {
	case StatusWorking:
		ls.Phase = PhaseWorking
	case StatusIdle, StatusDone:
		ls.Phase = PhaseIdle
	case StatusBlocked:
		ls.Phase, ls.Kind = PhaseBlocked, t.Status.Kind
	case StatusError:
		ls.Phase = PhaseError
	default:
		ls.Phase, ls.Msg = PhaseUnknown, t.Status.State
	}
	return ls
}

// String renders the state for humans: "working", "blocked (question): which colour?",
// "exited 1 (exited)".
func (s LiveState) String() string {
	switch s.Phase {
	case PhaseBlocked:
		out := string(s.Phase)
		if s.Kind != "" {
			out += " (" + s.Kind + ")"
		}
		if s.Msg != "" {
			out += ": " + s.Msg
		}
		return out
	case PhaseExited:
		out := string(s.Phase)
		if s.ExitCode != nil {
			out += fmt.Sprintf(" %d", *s.ExitCode)
		}
		if s.Reason != "" {
			out += " (" + s.Reason + ")"
		}
		return out
	case PhaseUnknown:
		return fmt.Sprintf("unknown status %q", s.Msg)
	default:
		return string(s.Phase)
	}
}

// TrustPrompt reports whether s is Claude Code's folder-trust dialog: the one prompt dispatch
// answers by itself.
func (s LiveState) TrustPrompt() bool {
	return s.Phase == PhaseBlocked && s.Kind == BlockedPermission && s.Msg == "trust this folder"
}
