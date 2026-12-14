package dispatch

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
)

// ErrNoResume is ResumeArgv's error for an agent with no Resume command.
var ErrNoResume = errors.New("no resume command")

// ResumeArgv returns agent's Resume command resuming Claude Code session id (its
// config.SessionPlaceholder replaced by id), once transcript (cost.Find, in tests a fake) has
// found the session's transcript. It fails with ErrNoResume when agent has no Resume, and with
// transcript's error (wrapping cost.ErrNoTranscript when the transcript is gone, or always when
// transcript is nil) otherwise. A role that isn't resumed starts its Command (ExpandSession).
func ResumeArgv(agent config.Agent, id string, transcript func(id string) (string, error)) ([]string, error) {
	if len(agent.Resume) == 0 {
		return nil, ErrNoResume
	}
	if transcript == nil {
		return nil, cost.ErrNoTranscript
	}
	if _, err := transcript(id); err != nil {
		return nil, err
	}
	argv := slices.Clone(agent.Resume)
	for i, a := range argv {
		argv[i] = strings.ReplaceAll(a, config.SessionPlaceholder, id)
	}
	return argv, nil
}

// ExpandSession returns a copy of argv with every config.SessionPlaceholder replaced by one fresh
// random (v4) UUID, and that id; with no placeholder in argv it returns argv unchanged and "".
// Each call makes a new id, so every launch of an agent gets a session of its own.
func ExpandSession(argv []string) ([]string, string) {
	out := slices.Clone(argv)
	if !slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, config.SessionPlaceholder) }) {
		return out, ""
	}
	id := newUUID()
	for i, a := range out {
		out[i] = strings.ReplaceAll(a, config.SessionPlaceholder, id)
	}
	return out, id
}

// SessionDetail is what a start event's detail gains for an agent with session id: ", session
// <id>", or "" when it has none.
func SessionDetail(id string) string {
	if id == "" {
		return ""
	}
	return ", session " + id
}

// newUUID is a random RFC 4122 version 4 UUID.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
