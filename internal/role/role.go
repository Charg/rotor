// Package role keeps the record of the Claude Code session each role (mgmt, the planner) runs:
// <data>/state/roles/<role>.json. Claude Code's SessionStart hook writes it through `rotor role
// session` whenever the session's id changes (startup, resume, /clear, compaction), so it names
// the conversation the role's tab shows now. rotor init reads it to resume that conversation
// when it restarts the role. It imports only internal/home.
package role

import (
	"github.com/Charg/rotor/internal/home"

	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Env names the role of the terminal an agent runs in. rotor init sets it on the mgmt and planner
// terminals it starts; `rotor role session` records the session only when it is set to one of them.
const Env = "ROTOR_ROLE"

// Dir is where the records live, relative to the project's data directory.
const Dir = home.State + "/roles"

// Record is a role's live session.
type Record struct {
	Session string `json:"session"`
}

// Path is role's record under the project's data directory data.
func Path(data, role string) string { return filepath.Join(data, Dir, role+".json") }

// Load returns role's record. With no record it returns a zero Record and no error.
func Load(data, role string) (Record, error) {
	b, err := os.ReadFile(Path(data, role))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", Path(data, role), err)
	}
	return r, nil
}

// Save writes role's record, only when its content changes: any write under state/ wakes the
// reconciler. It reports whether it wrote.
func Save(data, role string, r Record) (bool, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return false, err
	}
	b = append(b, '\n')
	path := Path(data, role)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return false, errors.Join(err, os.Remove(tmp))
	}
	return true, nil
}

// Context is what `rotor role session` tells role's Claude Code session it is, as the
// SessionStart hook's additionalContext: a pointer to the role's skill, not a copy of it. The hook
// runs on every session start (startup, resume, /clear, compaction), so the session keeps its role
// through all of them. It is empty for any role but mgmt and the planner.
func Context(role string) string {
	switch role {
	case "planner":
		return "This terminal is the project's rotor planner. For any request to create, file, add or " +
			"write a ticket, issue, bug, task or job, to shape, spec or ready one, or to work on the " +
			"concern inbox, use the rotor-planner skill. Tickets and jobs live in rotor's local tracker " +
			"under $ROTOR_JOBS (outside the repository), not in GitHub issues."
	case "mgmt":
		return "This terminal is the project's rotor mgmt agent. For a line starting `rotor: ` or a " +
			"request to look after rotor jobs, use the rotor-mgmt skill. Planning jobs happens in the " +
			"planner tab, not here."
	}
	return ""
}

// hookOutput is Claude Code's JSON output for a SessionStart hook.
type hookOutput struct {
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// HookOutput is the SessionStart hook output that gives role's session its Context, as one line
// of JSON, or nil when role has none.
func HookOutput(role string) []byte {
	c := Context(role)
	if c == "" {
		return nil
	}
	var o hookOutput
	o.HookSpecificOutput.HookEventName = "SessionStart"
	o.HookSpecificOutput.AdditionalContext = c
	b, err := json.Marshal(o)
	if err != nil {
		panic(err) // a struct of strings always marshals
	}
	return append(b, '\n')
}
