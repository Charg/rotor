package grade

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

// Record is what rotor remembers about a grading round: the grader it started and how far acting on
// the verdict got, so a step after a restart neither starts a second grader nor repeats an effect.
// It lives at RecordPath in the main checkout and is removed when the job leaves grading.
type Record struct {
	// Round is the submission this record is for (see Round). A record for another round is stale.
	Round    int    `json:"round"`
	Terminal string `json:"terminal"`
	Space    string `json:"space,omitempty"`
	Tab      string `json:"tab,omitempty"`
	// Session is the grader's session id, when its command carries config.SessionPlaceholder.
	Session string `json:"session,omitempty"`
	// Head is the commit of the job's branch a ticket's grader judges, saved with a satisfied
	// verdict as the ticket's Kept.
	Head string `json:"head,omitempty"`
	// Config is the fingerprint of what a ticket's grader was launched under (ticketConfig), saved
	// with a satisfied verdict in the ticket's Kept.
	Config string `json:"config,omitempty"`
	// Turn is the grader's turn when its prompt went in; it has answered once its turn is past it.
	Turn uint64 `json:"turn"`
	// Retries is how many more graders were started this round after an unusable verdict.
	Retries int `json:"retries,omitempty"`
	// Problem is why the previous grader's verdict was unusable.
	Problem string `json:"problem,omitempty"`
	// Done: the verdict was valid and the grader removed. Sent: the feedback reached the worker.
	Done bool `json:"done,omitempty"`
	Sent bool `json:"sent,omitempty"`
	// Kept, on a job's ticket, marks it as keeping its satisfied verdict (its Kept) this round with
	// no grader: Regrade found nothing since that touches it. The record is Done.
	Kept bool `json:"kept,omitempty"`
	// Unusable, on a job's ticket, is why its graders gave no usable verdict twice: the
	// ticket counts as failed.
	Unusable string `json:"unusable,omitempty"`
}

// RecordPath is <data>/state/graders/<NNNNN>-<NN>.json for a job's ticket, <NNNNN>.json for the
// job itself (ticket.JobID).
func RecordPath(data string, id ticket.ID) string {
	name := fmt.Sprintf("%05d-%02d.json", id.Job, id.Number)
	if id.IsJob() {
		name = fmt.Sprintf("%05d.json", id.Job)
	}
	return filepath.Join(data, home.State, "graders", name)
}

// GraderRecordPath is where the record of the grader judging id lives: RecordPath for a ticket, and
// <data>/state/graders/<NNNNN>-unit.json for a whole-unit grader judging the job itself
// (ticket.JobID), apart from the job's own record, which tracks the round's feedback.
func GraderRecordPath(data string, id ticket.ID) string {
	if id.IsJob() {
		return filepath.Join(data, home.State, "graders", fmt.Sprintf("%05d-unit.json", id.Job))
	}
	return RecordPath(data, id)
}

// LoadRecord reads id's grading record; a missing one is the zero Record (round 0).
func LoadRecord(data string, id ticket.ID) (Record, error) {
	return loadRecordAt(RecordPath(data, id))
}

// LoadGraderRecord reads the record of the grader judging id (GraderRecordPath); a missing one is
// the zero Record.
func LoadGraderRecord(data string, id ticket.ID) (Record, error) {
	return loadRecordAt(GraderRecordPath(data, id))
}

func loadRecordAt(path string) (Record, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

func saveRecord(data string, id ticket.ID, r Record) error {
	return saveRecordAt(RecordPath(data, id), r)
}

func saveGraderRecord(data string, id ticket.ID, r Record) error {
	return saveRecordAt(GraderRecordPath(data, id), r)
}

func saveRecordAt(path string, r Record) error {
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

func removeRecord(data string, id ticket.ID) error { return removeAt(RecordPath(data, id)) }

func removeGraderRecord(data string, id ticket.ID) error { return removeAt(GraderRecordPath(data, id)) }

func removeAt(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
