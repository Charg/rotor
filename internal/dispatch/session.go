package dispatch

import (
	"crypto/rand"
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/config"
)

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
