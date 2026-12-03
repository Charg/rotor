package dispatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Charg/rotor/internal/ticket"
)

// Stand-in for app.LoadState (ticket 05): delete once it lands.
// appStateFile records the project's space in the desktop app, under the main checkout. rotor init
// writes it.
const appStateFile = ticket.RotorDir + "/app.json"

// spaceID returns the project's space id from appStateFile, or "" when there is none.
func spaceID(root string) (string, error) {
	path := filepath.Join(root, appStateFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var s struct {
		SpaceID string `json:"space_id"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return s.SpaceID, nil
}
