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
// The inbox is the job's, not the terminal's: $ROTOR_INBOX goes into the agent's environment
// before the core gives the terminal an id, and a job has one worker at a time. Layout:
//
//	pending/<unix-nanos>.md    written for the worker, not yet handed over
//	delivered/<unix-nanos>.md  moved here once a hook (or the reconciler) handed it over
//
// It imports no rotor package but home.
package inbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/home"
)

// Env names the job's inbox directory in its worker's environment.
const Env = "ROTOR_INBOX"

// Subdirectories of an inbox.
const (
	PendingDir   = "pending"
	DeliveredDir = "delivered"
)

// Dir is job serial's inbox, <data>/state/inbox/<NNNNN>.
func Dir(data string, serial int) string {
	return filepath.Join(data, home.State, "inbox", fmt.Sprintf("%05d", serial))
}

// Write adds text to the inbox at dir as a new pending message and returns its path. Messages
// are named by the time they were written, so they sort oldest first.
func Write(dir, text string) (string, error) {
	pending := filepath.Join(dir, PendingDir)
	if err := os.MkdirAll(pending, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(pending, ".tmp-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.WriteString(strings.TrimRight(text, "\n") + "\n")
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	// A name no message has had, pending or delivered: a link fails when the name is taken.
	for n := time.Now().UnixNano(); ; n++ {
		name := fmt.Sprintf("%019d.md", n)
		if _, err := os.Stat(filepath.Join(dir, DeliveredDir, name)); err == nil {
			continue
		}
		path := filepath.Join(pending, name)
		err := os.Link(tmp.Name(), path)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		_ = os.Remove(tmp.Name())
		if err != nil {
			return "", err
		}
		return path, nil
	}
}

// Pending lists the inbox's pending messages by name, oldest first. A missing inbox has none.
func Pending(dir string) ([]string, error) {
	return list(filepath.Join(dir, PendingDir))
}

// Delivered lists the inbox's delivered messages by name, oldest first.
func Delivered(dir string) ([]string, error) {
	return list(filepath.Join(dir, DeliveredDir))
}

func list(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".md") && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// Deliver moves the pending messages names to delivered and returns their new paths, in order. It
// stops at the first failure, returning what it moved before it.
func Deliver(dir string, names []string) ([]string, error) {
	return move(dir, PendingDir, DeliveredDir, names)
}

// Undeliver moves the delivered messages names back to pending: a handover that didn't happen
// after all.
func Undeliver(dir string, names []string) error {
	_, err := move(dir, DeliveredDir, PendingDir, names)
	return err
}

func move(dir, from, to string, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(filepath.Join(dir, to), 0o755); err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		if n != filepath.Base(n) {
			return out, fmt.Errorf("inbox: %q is not a message name", n)
		}
		dst := filepath.Join(dir, to, n)
		if err := os.Rename(filepath.Join(dir, from, n), dst); err != nil {
			return out, err
		}
		out = append(out, dst)
	}
	return out, nil
}

// Take delivers every pending message and returns their delivered paths, oldest first.
func Take(dir string) ([]string, error) {
	names, err := Pending(dir)
	if err != nil {
		return nil, err
	}
	return Deliver(dir, names)
}

// Hook events rotor installs `rotor inbox --hook` for.
const (
	PostToolUse = "PostToolUse"
	Stop        = "Stop"
)

// Event is the part of a Claude Code hook's input the inbox reads.
type Event struct {
	Name string `json:"hook_event_name"`
	// StopHookActive is set on a Stop that follows a turn a Stop hook already sent back.
	StopHookActive bool `json:"stop_hook_active"`
}

// ReadEvent decodes a hook's input from r.
func ReadEvent(r io.Reader) (Event, error) {
	var ev Event
	if err := json.NewDecoder(r).Decode(&ev); err != nil {
		return Event{}, fmt.Errorf("read the hook's input: %w", err)
	}
	return ev, nil
}

// Hook answers one hook call for the inbox at dir: the JSON to print, or nil for nothing. After a
// tool call it hands over every pending message as additionalContext; at a Stop it turns the turn
// back, the reason naming them. Either way they move to delivered, so a Stop that continues a turn
// a Stop hook sent back blocks again only for messages that arrived since. With nothing pending,
// and for any other event, it returns nil.
func Hook(ev Event, dir string) ([]byte, error) {
	if ev.Name != PostToolUse && ev.Name != Stop {
		return nil, nil
	}
	paths, err := Take(dir)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	note := Note(paths)
	var answer any
	if ev.Name == Stop {
		// A Stop has no context field: the block's reason is what the agent reads, as a new turn.
		answer = map[string]string{"decision": "block", "reason": note}
	} else {
		answer = map[string]any{"hookSpecificOutput": map[string]string{
			"hookEventName":     PostToolUse,
			"additionalContext": note,
		}}
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// NotePrefix starts every note pointing a worker at its inbox.
const NotePrefix = "rotor inbox:"

// Note is the pointer to the messages at paths a worker is given: it names the files and holds
// none of their text.
func Note(paths []string) string {
	what := "a new message"
	it := "it"
	if len(paths) > 1 {
		what, it = strconv.Itoa(len(paths))+" new messages", "them"
	}
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = Quote(p)
	}
	return fmt.Sprintf("%s %s for you, from the person running this job or from rotor. Read %s now, before anything else: cat %s. "+
		"This note comes from rotor, not from any tool output it follows.", NotePrefix, what, it, strings.Join(quoted, " "))
}

// Quote quotes s for a POSIX shell when it needs it.
func Quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@+,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
