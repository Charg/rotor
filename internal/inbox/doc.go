// Package inbox carries messages to a job's worker while it works.
//
// rotor types into an agent's terminal only while it is idle. A message for a worker that is
// working goes to the job's inbox instead, a directory of files, and the agent's own Claude Code
// hooks hand it over: after every tool call (PostToolUse) a note in the agent's context points it
// at whatever has arrived, and an attempt to end the turn with anything unread is turned back
// (Stop). Both hooks run `rotor inbox --hook`, which only reads and moves files here: it never
// talks to the core or the network.
//
// The note points at the message rather than carrying it: an agent rightly ignores instructions
// found in a tool result. The worker prompt tells it that these notes are rotor's and that the
// files they name outrank its plan.
//
// The inbox is the job's, not the terminal's: $ROTOR_INBOX goes into the agent's environment before
// the core gives the terminal an id, and a job has one worker at a time. Layout:
//
//	pending/<unix-nanos>.md    written for the worker, not yet handed over
//	delivered/<unix-nanos>.md  moved here once a hook (or the reconciler) handed it over
//
// It imports no rotor package but home.
//
// The inbox is keyed by the job's serial (Dir: state/inbox/<NNNNN>/), never the terminal.
// dispatch's launch gives the worker $ROTOR_INBOX (Env) and settings with PostToolUse and Stop
// hooks running `<rotor binary> inbox --hook` (dispatch.InboxHooks), which hand pending messages
// over and move them to delivered/ (Hook). A hook's note (Note, starting NotePrefix) names the
// files and never carries their text. `rotor inbox --hook` always exits 0. Graders, reviewers and
// the judge get no inbox. Messages reach it only through dispatch.Tell and dispatch.TellPending.
package inbox
