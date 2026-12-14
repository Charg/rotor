package dispatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// Record is what dispatch remembers about a worker beyond the job's frontmatter: the app tab it
// runs in, which reap closes, and its session id. It lives at RecordPath in the main checkout.
type Record struct {
	Terminal string `json:"terminal"`
	Space    string `json:"space,omitempty"`
	Tab      string `json:"tab,omitempty"`
	// Session is the agent's session id, when its command carries config.SessionPlaceholder.
	Session string `json:"session,omitempty"`
}

// RecordPath is <data>/state/workers/<NNNNN>.json for a job, given as its ticket.JobID.
func RecordPath(data string, id ticket.ID) string {
	return filepath.Join(data, home.State, "workers", fmt.Sprintf("%05d.json", id.Job))
}

// LoadRecord reads id's worker record; a missing one is the zero Record.
func LoadRecord(data string, id ticket.ID) (Record, error) {
	b, err := os.ReadFile(RecordPath(data, id))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", RecordPath(data, id), err)
	}
	return r, nil
}

func saveRecord(data string, id ticket.ID, r Record) error {
	path := RecordPath(data, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func removeRecord(data string, id ticket.ID) error {
	if err := os.Remove(RecordPath(data, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
