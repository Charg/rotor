package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// VerdictDir is where graders write verdicts, relative to the main checkout.
const VerdictDir = ticket.RotorDir + "/verdicts"

// Verdict is a grader's verdict file, .rotor/verdicts/<NNNNN>-<NN>.json.
type Verdict struct {
	Verdict  string      `json:"verdict"`
	Criteria []Criterion `json:"criteria"`
	Feedback string      `json:"feedback"`
}

// Criterion is one acceptance criterion as the grader judged it.
type Criterion struct {
	Text     string `json:"text"`
	Met      bool   `json:"met"`
	Evidence string `json:"evidence"`
}

// Files is everything the board reads from the main checkout: the tickets, the event log and the
// verdicts. It is rebuilt whole on every change, so the board never holds half an update.
type Files struct {
	Store    *ticket.Store
	Events   []events.Event
	Verdicts map[ticket.ID]Verdict
	// Since is when each ticket entered its current status: its last transition into it in the event
	// log, else the file's modification time.
	Since map[ticket.ID]time.Time
	// Err is a failure to read the event log or verdicts. The tickets are still usable.
	Err error
}

// LoadFiles reads the board's files under the main checkout root. Only a failure to list the
// tickets is an error; a bad event log or verdict lands in Files.Err.
func LoadFiles(root string) (Files, error) {
	store, err := ticket.Load(root)
	if err != nil {
		return Files{}, err
	}
	f := Files{Store: store, Verdicts: map[ticket.ID]Verdict{}, Since: map[ticket.ID]time.Time{}}
	var errs []error
	f.Events, err = events.Read(root)
	if err != nil {
		errs = append(errs, err)
	}
	for _, t := range store.Tickets {
		if info, err := os.Stat(t.Path); err == nil {
			f.Since[t.ID] = info.ModTime()
		}
		v, err := readVerdict(root, t.ID)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			errs = append(errs, err)
		default:
			f.Verdicts[t.ID] = v
		}
	}
	for _, e := range f.Events {
		id, err := ticket.ParseID(e.Ticket)
		if err != nil || e.To == "" {
			continue
		}
		if t := store.Get(id); t != nil && string(t.Status) == e.To {
			f.Since[id] = e.TS
		}
	}
	f.Err = errors.Join(errs...)
	return f, nil
}

func verdictPath(root string, id ticket.ID) string {
	return filepath.Join(root, VerdictDir, fmt.Sprintf("%05d-%02d.json", id.Feature, id.Number))
}

func readVerdict(root string, id ticket.ID) (Verdict, error) {
	path := verdictPath(root, id)
	data, err := os.ReadFile(path)
	if err != nil {
		return Verdict{}, err
	}
	var v Verdict
	if err := json.Unmarshal(data, &v); err != nil {
		return Verdict{}, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}
