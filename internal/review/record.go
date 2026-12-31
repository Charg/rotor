package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// States of a reviewer's or the judge's record.
const (
	// Running: started this round, its output not collected yet.
	Running = "running"
	// Done: its output was valid and collected (findings, or the judge's report), and it was removed.
	Done = "done"
	// Gave up: its output was unusable twice (Record.Problem): a failed reviewer, or a failed judge.
	GaveUp = "failed"
	// Skipped: the reviewer doesn't apply to the round's diff (config.Reviewer.Applies), so nothing
	// was started for it. Also its status in the report (ReviewerStatus).
	Skipped = "skipped"
)

// Record is what rotor remembers about one reviewer (or the judge) of a job's review round, so a
// step after a restart neither starts a second agent nor repeats an effect. It lives at
// RecordPath and is removed when the job leaves review.
type Record struct {
	// Round is the review round it is for (Round); a record of another round is stale.
	Round int `json:"round"`
	// SHA is the commit under review.
	SHA      string `json:"sha"`
	Terminal string `json:"terminal,omitempty"`
	Space    string `json:"space,omitempty"`
	Tab      string `json:"tab,omitempty"`
	// Session is the agent's session id, when its command carries config.SessionPlaceholder.
	Session string `json:"session,omitempty"`
	// Config is the fingerprint of what the agent was launched under (reviewerConfig, judgeConfig):
	// its part of the report's Config.
	Config string `json:"config,omitempty"`
	// Turn is the agent's turn when its prompt went in; it has answered once its turn is past it.
	Turn     uint64 `json:"turn,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	// Retries is how many more agents were started this round after unusable output.
	Retries int `json:"retries,omitempty"`
	// Problem is why the previous launch's output was unusable.
	Problem string `json:"problem,omitempty"`
	State   string `json:"state,omitempty"`
	// Waiting says why the agent hasn't started (no free slot for its review worktree,
	// internal/slot); the step tries again next pass. A waiting record has no State.
	Waiting string `json:"waiting,omitempty"`
	// Replaces and ReplacesSession, on a waiting record, are the bricked agent its start
	// replaces (limit.Replaced): a replacement that waits for a slot is still one when it starts.
	Replaces        string `json:"replaces,omitempty"`
	ReplacesSession string `json:"replaces_session,omitempty"`
	// Sent, on the judge's record, marks the changes requested as delivered to the worker (or
	// parked for the next one).
	Sent bool `json:"sent,omitempty"`
}

// next is the record an agent of round starts with, reviewing sha: a fresh one, or, when r waits
// for a slot in that round, one that keeps its retries, problem and the agent it replaces.
func (r Record) next(round int, sha string) Record {
	n := Record{Round: round, SHA: sha}
	if r.Round == round && r.Waiting != "" {
		n.Retries, n.Problem = r.Retries, r.Problem
		n.Replaces, n.ReplacesSession = r.Replaces, r.ReplacesSession
	}
	return n
}

// LoadRecord reads the record of reviewer name (or Judge) of job serial; a missing one is the zero
// Record (round 0).
func LoadRecord(data string, serial int, name string) (Record, error) {
	path := RecordPath(data, serial, name)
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

// saveRecord writes a reviewer's or the judge's record, only when its content changes.
func saveRecord(data string, serial int, name string, r Record) error {
	return writeJSON(RecordPath(data, serial, name), r)
}

// writeJSON writes v to path as indented JSON, creating its directory, only when the content
// changes (a write under state/ wakes the reconciler).
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// RoundOf is job serial's review round in the event log evs: the number of times it has entered
// review. Each entry is a full review, so the round never repeats.
func RoundOf(evs []events.Event, serial int) int {
	id := ticket.JobID(serial).String()
	n := 0
	for _, e := range evs {
		if e.Ticket == id && e.To == string(ticket.Review) && e.From != string(ticket.Review) {
			n++
		}
	}
	return n
}

// SentBack is how many times review has sent job serial back to its worker (review →
// in-progress) in evs since it last went ready → in-progress, so a retried job starts over: the
// rounds max_review_rounds bounds. They never count against max_attempts.
func SentBack(evs []events.Event, serial int) int {
	id := ticket.JobID(serial).String()
	n := 0
	for _, e := range evs {
		switch {
		case e.Ticket != id:
		case e.From == string(ticket.Ready) && e.To == string(ticket.InProgress):
			n = 0
		case e.From == string(ticket.Review) && e.To == string(ticket.InProgress):
			n++
		}
	}
	return n
}
