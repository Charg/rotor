package ship

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// Outcome is how a build attempt went.
type Outcome string

// Build outcomes.
const (
	Building Outcome = "building"
	Built    Outcome = "built"
	Failed   Outcome = "failed"
)

// Attempt is a repo's latest build attempt.
type Attempt struct {
	SHA string `json:"sha"`
	// Prev is the commit shipped before it ("" for the first).
	Prev    string    `json:"prev,omitempty"`
	Outcome Outcome   `json:"outcome"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	// Tail is a failed build's reason and the last lines of its output.
	Tail string `json:"tail,omitempty"`
	// Terminal is the core terminal running it, when the reconciler started it in one.
	Terminal string `json:"terminal,omitempty"`
	// Ran is set once the build itself started (Shipper.Build), not only its claim (Hook.Start).
	Ran bool `json:"ran,omitempty"`
	// Pinned is set on a build of a commit a person named (rotor ship --sha): it is kept and
	// delivered, but Shipped doesn't move to it.
	Pinned bool `json:"pinned,omitempty"`
}

// Kept is a build whose artifacts rotor keeps.
type Kept struct {
	SHA  string    `json:"sha"`
	Prev string    `json:"prev,omitempty"`
	At   time.Time `json:"at"`
}

// Delivery is a kept build waiting to be delivered, and its retry state.
type Delivery struct {
	SHA string `json:"sha"`
	// Attempts counts its failed tries; Next is when it is next due (zero: now).
	Attempts int       `json:"attempts,omitempty"`
	Next     time.Time `json:"next,omitzero"`
	// FirstFailure is when its first try failed; Error the last failure's reason and output tail.
	FirstFailure time.Time `json:"first_failure,omitzero"`
	Error        string    `json:"error,omitempty"`
	// Started is when its current try was started, until it ends; Terminal the core terminal it
	// runs in, when the reconciler started it in one.
	Started  time.Time `json:"started,omitzero"`
	Terminal string    `json:"terminal,omitempty"`
	// Requested is set on the delivery of a pinned build: it is tried before the branch builds
	// again, which would replace it.
	Requested bool `json:"requested,omitempty"`
}

// Request is a person's request for a build (rotor ship): of SHA, or of the head when "".
type Request struct {
	SHA string    `json:"sha,omitempty"`
	At  time.Time `json:"at"`
}

// Record is a repo's ship state (Path).
type Record struct {
	// Shipped is the commit last shipped: built, or skipped by when.
	Shipped   string    `json:"shipped,omitempty"`
	ShippedAt time.Time `json:"shipped_at,omitzero"`
	Attempt   *Attempt  `json:"attempt,omitempty"`
	// Builds are the kept builds, newest first.
	Builds   []Kept    `json:"builds,omitempty"`
	Delivery *Delivery `json:"delivery,omitempty"`
	// Delivered is the last build delivered.
	Delivered   string    `json:"delivered,omitempty"`
	DeliveredAt time.Time `json:"delivered_at,omitzero"`
	Request     *Request  `json:"request,omitempty"`
	// LostStarts counts the claims in a row lost before their build ran (MarkLost).
	LostStarts int `json:"lost_starts,omitempty"`
}

// Building reports whether a build is under way (or starting).
func (r Record) Building() bool { return r.Attempt != nil && r.Attempt.Outcome == Building }

// Delivering reports whether a delivery try is under way (or starting).
func (r Record) Delivering() bool { return r.Delivery != nil && !r.Delivery.Started.IsZero() }

// Build returns the kept build of sha.
func (r Record) Build(sha string) (Kept, bool) {
	for _, b := range r.Builds {
		if b.SHA == sha {
			return b, true
		}
	}
	return Kept{}, false
}

// Dir holds the ship records and the lane: <data>/state/ship.
func Dir(data string) string { return filepath.Join(data, home.State, "ship") }

// Path is repo's record, <data>/state/ship/<repo>.json.
func Path(data, repo string) string { return filepath.Join(Dir(data), repo+".json") }

// Load reads repo's record; a missing one is the zero Record.
func Load(data, repo string) (Record, error) {
	var r Record
	b, err := os.ReadFile(Path(data, repo))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("%s: %w", Path(data, repo), err)
	}
	return r, nil
}

// LoadAll reads every repo's record under data, by repo. A record that can't be read is in bad
// with why, not in recs; err is a failure to list them at all. No records is no error.
func LoadAll(data string) (recs map[string]Record, bad map[string]error, err error) {
	ents, err := os.ReadDir(Dir(data))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	recs, bad = map[string]Record{}, map[string]error{}
	for _, ent := range ents {
		repo, ok := strings.CutSuffix(ent.Name(), ".json")
		if !ok || ent.IsDir() {
			continue
		}
		if r, err := Load(data, repo); err != nil {
			bad[repo] = err
		} else {
			recs[repo] = r
		}
	}
	return recs, bad, nil
}

// Update edits repo's record under the ticket lock and writes it only when its content changed.
// It returns the record as edited.
func Update(data, repo string, edit func(*Record) error) (Record, error) {
	unlock, err := ticket.Lock(data)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	r, err := Load(data, repo)
	if err != nil {
		return Record{}, err
	}
	if err := edit(&r); err != nil {
		return r, err
	}
	return r, save(data, repo, r)
}

// save writes r as repo's record unless the file already holds it.
func save(data, repo string, r Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := Path(data, repo)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return ticket.WriteAtomic(path, b)
}
