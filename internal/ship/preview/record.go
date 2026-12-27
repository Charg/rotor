package preview

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// Outcome is how a preview build attempt went.
type Outcome string

// Build outcomes.
const (
	Building Outcome = "building"
	Built    Outcome = "built"
	Failed   Outcome = "failed"
	// Skipped: the job's diff changes no file a [preview] when glob matches, so it has no preview
	// and its PR doesn't wait for one.
	Skipped Outcome = "skipped"
)

// Attempt is a job's latest preview build attempt.
type Attempt struct {
	// SHA is the branch head it builds.
	SHA     string    `json:"sha"`
	Outcome Outcome   `json:"outcome"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	// Tail is a failed build's reason and the last lines of its output; a skip's reason.
	Tail string `json:"tail,omitempty"`
	// Terminal is the core terminal running it, when the reconciler started it in one.
	Terminal string `json:"terminal,omitempty"`
	// Ran is set once the build itself started, not only its claim.
	Ran bool `json:"ran,omitempty"`
	// Bounced is set on a failed attempt once the job was sent back to its worker for it.
	Bounced bool `json:"bounced,omitempty"`
}

// Delivery is a built preview waiting to be delivered, and its retry state.
type Delivery struct {
	SHA string `json:"sha"`
	// Attempts counts its failed tries; Next is when it is next due (zero: now).
	Attempts int       `json:"attempts,omitempty"`
	Next     time.Time `json:"next,omitzero"`
	// FirstFailure is when its first try failed; Error the last failure's reason and output tail.
	FirstFailure time.Time `json:"first_failure,omitzero"`
	Error        string    `json:"error,omitempty"`
	// Started is when its current try was started, until it ends; Terminal the core terminal it
	// runs in.
	Started  time.Time `json:"started,omitzero"`
	Terminal string    `json:"terminal,omitempty"`
}

// Request is a person's request for a rebuild of the job's preview at its head (rotor preview).
type Request struct {
	At time.Time `json:"at"`
}

// Record is a job's preview state (Path).
type Record struct {
	// Repo is the job's repo.
	Repo    string   `json:"repo,omitempty"`
	Attempt *Attempt `json:"attempt,omitempty"`
	// Built is the head whose build ArtifactsDir holds.
	Built    string    `json:"built,omitempty"`
	BuiltAt  time.Time `json:"built_at,omitzero"`
	Delivery *Delivery `json:"delivery,omitempty"`
	// Delivered is the last build delivered.
	Delivered   string    `json:"delivered,omitempty"`
	DeliveredAt time.Time `json:"delivered_at,omitzero"`
	Request     *Request  `json:"request,omitempty"`
	// LostStarts counts the builds in a row whose process went without a result.
	LostStarts int `json:"lost_starts,omitempty"`
}

// Building reports whether a build is under way (or starting).
func (r Record) Building() bool { return r.Attempt != nil && r.Attempt.Outcome == Building }

// Delivering reports whether a delivery try is under way (or starting).
func (r Record) Delivering() bool { return r.Delivery != nil && !r.Delivery.Started.IsZero() }

// Ran reports whether a build of the job's preview ever ran, so its teardown has something to
// undo.
func (r Record) Ran() bool {
	return r.Built != "" || r.Delivered != "" || (r.Attempt != nil && r.Attempt.Ran)
}

// Gate is what a job's preview lets its merge do.
type Gate int

// Gates.
const (
	// GateWait: no build at the head yet, or one under way.
	GateWait Gate = iota
	// GateReady: the preview at the head has built, or the head needs none (skipped).
	GateReady
	// GateFailed: the build at the head failed, and the job wasn't sent back for it yet.
	GateFailed
)

// Gate says what r lets a job whose branch head is head do.
func (r Record) Gate(head string) Gate {
	a := r.Attempt
	switch {
	case a == nil || head == "" || a.SHA != head:
		return GateWait
	case a.Outcome == Built || a.Outcome == Skipped:
		return GateReady
	case a.Outcome == Failed && !a.Bounced:
		return GateFailed
	}
	return GateWait
}

// Dir holds the preview records: <data>/state/preview.
func Dir(data string) string { return filepath.Join(data, home.State, "preview") }

// Path is job id's record, <data>/state/preview/<NNNNN>.json.
func Path(data string, id ticket.ID) string { return filepath.Join(Dir(data), id.String()+".json") }

// Load reads job id's record; a missing one is the zero Record.
func Load(data string, id ticket.ID) (Record, error) {
	var r Record
	b, err := os.ReadFile(Path(data, id))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	return r, nil
}

// Exists reports whether job id has a record.
func Exists(data string, id ticket.ID) bool {
	_, err := os.Stat(Path(data, id))
	return err == nil
}

// LoadAll reads every job's record under data, by job ID. A record that can't be read is in bad
// with why; err is a failure to list them at all. No records is no error.
func LoadAll(data string) (recs map[ticket.ID]Record, bad map[ticket.ID]error, err error) {
	ents, err := os.ReadDir(Dir(data))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	recs, bad = map[ticket.ID]Record{}, map[ticket.ID]error{}
	for _, ent := range ents {
		name, ok := strings.CutSuffix(ent.Name(), ".json")
		if !ok || ent.IsDir() {
			continue
		}
		serial, err := strconv.Atoi(name)
		if err != nil || len(name) != 5 || serial <= 0 {
			continue
		}
		id := ticket.JobID(serial)
		if r, err := Load(data, id); err != nil {
			bad[id] = err
		} else {
			recs[id] = r
		}
	}
	return recs, bad, nil
}

// Update edits job id's record under the ticket lock and writes it only when its content
// changed. It returns the record as edited.
func Update(data string, id ticket.ID, edit func(*Record) error) (Record, error) {
	unlock, err := ticket.Lock(data)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	r, err := Load(data, id)
	if err != nil {
		return Record{}, err
	}
	if err := edit(&r); err != nil {
		return r, err
	}
	return r, save(data, id, r)
}

// save writes r as job id's record unless the file already holds it.
func save(data string, id ticket.ID, r Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := Path(data, id)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return ticket.WriteAtomic(path, b)
}

// MarkBounced marks job id's failed attempt at head as sent back to its worker, so the gate
// doesn't send it back again and the reconciler builds the head again once the job returns to
// merging.
func MarkBounced(data string, id ticket.ID, head string) error {
	_, err := Update(data, id, func(r *Record) error {
		if a := r.Attempt; a != nil && a.SHA == head && a.Outcome == Failed {
			a.Bounced = true
		}
		return nil
	})
	return err
}

// Log appends "preview: <detail>" to the event log on job id's key, actor rotor.
func Log(data string, id ticket.ID, detail string) error {
	return events.Append(data, events.Event{Ticket: id.String(), Actor: string(ticket.Rotor), Detail: "preview: " + detail})
}

// Short is a commit's first 12 characters.
func Short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// FirstLine is s's first line.
func FirstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
