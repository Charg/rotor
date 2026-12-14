// Package pause is the flag that stops the reconciler starting agents: state/paused, holding who
// paused it and when. It is a plain file, not something under the board lock, so `rotor pause`
// works while a board runs; the board's reconciler reads it every pass and its file watch picks a
// change up.
package pause

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Charg/rotor/internal/home"
)

// File is the flag, relative to the project's data directory.
const File = home.State + "/paused"

// Path is the flag under root.
func Path(data string) string { return filepath.Join(data, File) }

// State is who paused rotor and when.
type State struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

func (s State) String() string {
	return "paused by " + s.By + " at " + s.At.Local().Format("2006-01-02 15:04")
}

// Read returns the flag; ok is false when rotor isn't paused.
func Read(data string) (s State, ok bool, err error) {
	b, err := os.ReadFile(Path(data))
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		// Still paused: whoever made the file meant it.
		return State{By: "unknown"}, true, fmt.Errorf("%s: %w", File, err)
	}
	return s, true, nil
}

// Set raises the flag.
func Set(data string, s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := Path(data)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Clear lowers the flag. One that isn't raised is fine.
func Clear(data string) error {
	if err := os.Remove(Path(data)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
