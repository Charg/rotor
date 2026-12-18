package reconcile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// RecordDir is where the reconciler keeps its last decision, relative to the main checkout.
const RecordDir = home.State + "/reconcile"

// RecordPath is <data>/state/reconcile/last.json.
func RecordPath(data string) string { return filepath.Join(data, RecordDir, "last.json") }

// RecordHeartbeat is how old Record.Checked may get before an unchanged pass rewrites the record
// anyway, so a board can tell a reconciler that has nothing new to say from one that stopped.
const RecordHeartbeat = 30 * time.Second

// Record is the reconciler's last decision, as every board reads it: the jobs it holds back and
// what it will do next.
type Record struct {
	// At is when the reconciler first made this decision.
	At time.Time `json:"at"`
	// Checked is the last pass that confirmed it (at most RecordHeartbeat old while one runs).
	Checked time.Time `json:"checked"`
	Waiting []Wait    `json:"waiting,omitempty"`
	// Goals are the goals whose director tick is held back (Wait.Goal set).
	Goals []Wait `json:"goals,omitempty"`
	// Next are the actions the next pass will take, as Action.String.
	Next []string `json:"next,omitempty"`
}

// Wait returns the record's wait on id, if it holds id back.
func (r *Record) Wait(id ticket.ID) (Wait, bool) {
	if r == nil {
		return Wait{}, false
	}
	for _, w := range r.Waiting {
		if w.ID == id {
			return w, true
		}
	}
	return Wait{}, false
}

// LoadRecord reads the last decision under root; a missing file is nil and no error.
func LoadRecord(data string) (*Record, error) {
	path := RecordPath(data)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// recordOf is pass p's decision as a record, continuing prev: a wait prev already had keeps its
// Since, a new one starts at p.At.
func recordOf(p Pass, prev *Record) Record {
	r := Record{At: p.At, Checked: p.At}
	for _, w := range p.Waiting {
		w.Since = p.At
		if prev != nil {
			for _, o := range prev.Waiting {
				if w.same(o) && !o.Since.IsZero() {
					w.Since = o.Since
				}
			}
		}
		r.Waiting = append(r.Waiting, w)
	}
	for _, w := range p.Goals {
		w.Since = p.At
		if prev != nil {
			for _, o := range prev.Goals {
				if w.same(o) && !o.Since.IsZero() {
					w.Since = o.Since
				}
			}
		}
		r.Goals = append(r.Goals, w)
	}
	for _, a := range p.Next {
		r.Next = append(r.Next, a.String())
	}
	return r
}

// record writes pass p's decision to RecordPath when it differs from the last one written, or that
// one is older than RecordHeartbeat. The first pass after a restart reads the last record back, so
// a hold keeps its Since. It returns the decision with every wait's Since filled in.
func (r *Reconciler) record(p Pass) (Record, error) {
	data := r.data()
	if !r.loaded {
		prev, err := LoadRecord(data)
		if err != nil {
			// A corrupt record is replaced; holds then start over.
			prev = nil
		}
		r.last, r.loaded = prev, true
	}
	next := recordOf(p, r.last)
	if r.last != nil {
		next.At = r.last.At
		next.Checked = r.last.Checked
		if sameRecord(next, *r.last) && p.At.Sub(r.last.Checked) < RecordHeartbeat {
			return next, nil
		}
		if !sameRecord(next, *r.last) {
			next.At = p.At
		}
		next.Checked = p.At
	}
	if err := writeRecord(data, next); err != nil {
		return next, err
	}
	r.last = &next
	return next, nil
}

// sameRecord reports whether a and b hold the same decision, ignoring their times.
func sameRecord(a, b Record) bool {
	a.At, a.Checked, b.At, b.Checked = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

// writeRecord replaces the record atomically: a temp file in the same directory, then a rename.
func writeRecord(data string, rec Record) error {
	path := RecordPath(data)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".last-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// UnmarshalJSON reads a wait as Record writes it: ids as "<NNNNN>" for a job or
// "<NNNNN>/<NN>" for a ticket.
func (w *Wait) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID     string    `json:"id"`
		Kind   WaitKind  `json:"kind"`
		On     []string  `json:"on"`
		Goal   string    `json:"goal"`
		Paths  []string  `json:"paths"`
		Until  time.Time `json:"until"`
		Reason string    `json:"reason"`
		Left   []string  `json:"left"`
		Unsafe []string  `json:"unsafe"`
		Since  time.Time `json:"since"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	id, err := parseUnit(raw.ID)
	if err != nil {
		return err
	}
	*w = Wait{ID: id, Kind: raw.Kind, Goal: raw.Goal, Paths: raw.Paths, Until: raw.Until, Reason: raw.Reason, Left: raw.Left, Unsafe: raw.Unsafe,
		Since: raw.Since}
	for _, s := range raw.On {
		on, err := parseUnit(s)
		if err != nil {
			return err
		}
		w.On = append(w.On, on)
	}
	return nil
}

// parseUnit parses a job id (<NNNNN>) or a ticket id (<NNNNN>/<NN>).
func parseUnit(s string) (ticket.ID, error) {
	if serial, err := job.ParseSerial(s); err == nil {
		return ticket.JobID(serial), nil
	}
	return ticket.ParseID(s)
}
