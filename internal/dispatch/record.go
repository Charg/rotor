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

// Record is what dispatch remembers about a worker beyond the ticket's frontmatter: the app tab it
// runs in, which reap closes. It lives at RecordPath in the main checkout.
type Record struct {
	Terminal string `json:"terminal"`
	Space    string `json:"space,omitempty"`
	Tab      string `json:"tab,omitempty"`
}

// RecordPath is <root>/.rotor/workers/<NNNNN>-<NN>.json for a ticket, <NNNNN>.json for a feature
// (ticket.FeatureID).
func RecordPath(root string, id ticket.ID) string {
	name := fmt.Sprintf("%05d-%02d.json", id.Feature, id.Number)
	if id.IsFeature() {
		name = fmt.Sprintf("%05d.json", id.Feature)
	}
	return filepath.Join(root, ticket.RotorDir, "workers", name)
}

// LoadRecord reads id's worker record; a missing one is the zero Record.
func LoadRecord(root string, id ticket.ID) (Record, error) {
	b, err := os.ReadFile(RecordPath(root, id))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", RecordPath(root, id), err)
	}
	return r, nil
}

func saveRecord(root string, id ticket.ID, r Record) error {
	path := RecordPath(root, id)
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

func removeRecord(root string, id ticket.ID) error {
	if err := os.Remove(RecordPath(root, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
