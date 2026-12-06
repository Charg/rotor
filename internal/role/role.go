// Package role keeps the record of the Claude Code session each role (mgmt, the planner) runs:
// .rotor/roles/<role>.json. Claude Code's SessionStart hook writes it through `rotor role
// session` whenever the session's id changes (startup, resume, /clear, compaction), so it names
// the conversation the role's tab shows now. rotor init reads it to resume that conversation
// when it restarts the role. It imports no rotor package.
package role

import (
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

// Dir is where the records live, relative to the main checkout.
const Dir = ".rotor/roles"

// Record is a role's live session.
type Record struct {
	Session string `json:"session"`
}

// Path is role's record under the main checkout root.
func Path(root, role string) string { return filepath.Join(root, Dir, role+".json") }

// Load returns role's record. With no record it returns a zero Record and no error.
func Load(root, role string) (Record, error) {
	b, err := os.ReadFile(Path(root, role))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", Path(root, role), err)
	}
	return r, nil
}

// Save writes role's record, only when its content changes: any write under .rotor/ wakes the
// reconciler. It reports whether it wrote.
func Save(root, role string, r Record) (bool, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return false, err
	}
	b = append(b, '\n')
	path := Path(root, role)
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
