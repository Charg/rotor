package app

import (
	"github.com/Charg/rotor/internal/home"

	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// StateFile is where a project remembers its space, under its data directory.
const StateFile = home.State + "/app.json"

// State is a project's place in the app. The space id is only a hint: re-validate it against
// List before use, since the person can close the space at any time.
type State struct {
	SpaceID string `json:"space_id"`
}

// LoadState reads root's StateFile. A missing file is the zero State.
func LoadState(data string) (State, error) {
	path := filepath.Join(data, StateFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// SaveState writes s to root's StateFile, creating its directory.
func SaveState(data string, s State) error {
	path := filepath.Join(data, StateFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
