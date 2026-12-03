// Package escalate tells the mgmt agent about events that need judgment: a ticket that failed,
// a feature whose tickets are all done, and a concern an agent raised into the inbox. Each escalation is a single line typed into the
// project's mgmt terminal (label rotor.role=mgmt) only when it is ready for input; until then it
// waits in <main>/.rotor/escalations.jsonl.
//
// What to escalate is derived from the ticket files and the event log (Detect), so it doesn't
// matter which code path failed a ticket. Each escalation has a key built from the event that
// caused it; the queue file records every key ever queued and how it ended, so a board that
// restarts neither repeats nor loses one.
package escalate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// File is the escalation queue's path relative to the main checkout.
const File = ticket.RotorDir + "/escalations.jsonl"

// Path returns the queue's path under the main checkout root.
func Path(root string) string { return filepath.Join(root, File) }

// Event is what an escalation is about.
type Event string

// Escalation events.
const (
	// Failed: a ticket went to failed. mgmt writes a handoff summary in the ticket's ## Comments.
	Failed Event = "failed"
	// FeatureDone: every ticket in a feature is done. mgmt reads the feature's results and proposes
	// an AGENTS.md diff to the human.
	FeatureDone Event = "feature-done"
	// Concern: an agent raised a concern into the inbox. mgmt deduplicates it, groups it into a
	// feature with the human and resolves it with where it went.
	Concern Event = "concern"
)

// Escalation is one message for mgmt.
type Escalation struct {
	// Key identifies the escalation across passes and restarts: the event, its subject and the
	// time of the transition that caused it (see Detect).
	Key   string `json:"key"`
	Event Event  `json:"event"`
	// Subject is a ticket ID (00001/04) for failed and concern, a feature directory (rotor-00001)
	// for feature-done.
	Subject string `json:"subject"`
}

// Line is the message mgmt is sent.
func (e Escalation) Line() string {
	see := "rotor ticket show " + e.Subject
	if e.Event == FeatureDone {
		see = "rotor ticket ls, .scratch/" + e.Subject + "/ and " + ticket.RotorDir + "/results/"
	}
	return fmt.Sprintf("rotor: %s %s - see %s", e.Event, e.Subject, see)
}

func (e Escalation) String() string { return string(e.Event) + " " + e.Subject }

// key builds an escalation's key. at is the time of the event-log transition that caused it, as
// written to the log, so it reads back the same after any restart; it tells a ticket that fails,
// is retried and fails again apart from the first failure. A zero at (no transition in the log,
// e.g. a hand-edited ticket) still gives one stable key.
func key(ev Event, subject string, at time.Time) string {
	return string(ev) + " " + subject + " " + at.UTC().Format(time.RFC3339Nano)
}

// Detect returns the escalations the project's current state calls for, oldest first:
//
//   - failed, for each failed ticket, keyed by its last transition into failed;
//   - feature-done, for each feature other than the inbox whose tickets all parsed and are all
//     done, keyed by the last of their transitions into done. A ticket added later and done again
//     makes a new key;
//   - concern, for each unresolved ticket of the concern inbox (feature serial inbox, 0 for none),
//     keyed by its creation in the log.
//
// It is pure; Relay compares its keys with the queue to find what is new.
func Detect(store *ticket.Store, evs []events.Event, inbox int) []Escalation {
	last := map[string]time.Time{} // "<ticket> <to>" -> last transition time
	for _, e := range evs {
		if e.To == string(ticket.Failed) || e.To == string(ticket.Done) || (e.From == "" && e.To == string(ticket.Draft)) {
			last[e.Ticket+" "+e.To] = e.TS
		}
	}
	type found struct {
		Escalation
		at time.Time
	}
	var out []found
	features := map[string]time.Time{}
	var order []string
	notDone := map[string]bool{}
	for _, t := range store.Tickets {
		if inbox != 0 && t.ID.Feature == inbox {
			if t.Status != ticket.Done {
				at := last[t.ID.String()+" "+string(ticket.Draft)]
				s := t.ID.String()
				out = append(out, found{Escalation{key(Concern, s, at), Concern, s}, at})
			}
			continue
		}
		if t.Status == ticket.Failed {
			at := last[t.ID.String()+" "+string(ticket.Failed)]
			s := t.ID.String()
			out = append(out, found{Escalation{key(Failed, s, at), Failed, s}, at})
		}
		f := FeatureDir(t)
		if _, seen := features[f]; !seen {
			order = append(order, f)
			features[f] = time.Time{}
		}
		if t.Status != ticket.Done {
			notDone[f] = true
			continue
		}
		if at := last[t.ID.String()+" "+string(ticket.Done)]; at.After(features[f]) {
			features[f] = at
		}
	}
	for _, p := range store.Problems {
		// A ticket that didn't parse may not be done.
		for _, f := range order {
			if strings.Contains(filepath.ToSlash(p.Path), "/"+ticket.ScratchDir+"/"+f+"/") {
				notDone[f] = true
			}
		}
	}
	for _, f := range order {
		if !notDone[f] {
			at := features[f]
			out = append(out, found{Escalation{key(FeatureDone, f, at), FeatureDone, f}, at})
		}
	}
	slices.SortStableFunc(out, func(a, b found) int { return a.at.Compare(b.at) })
	res := make([]Escalation, len(out))
	for i, f := range out {
		res[i] = f.Escalation
	}
	return res
}

// FeatureDir is the directory under .scratch that holds t's feature, e.g. rotor-00001.
func FeatureDir(t *ticket.Ticket) string {
	return fmt.Sprintf("%s-%05d", t.FeatureSlug, t.ID.Feature)
}

// State is where a queued escalation stands.
type State string

// Queue states. An escalation is queued once, then ends delivered or dropped.
const (
	Queued    State = "queued"
	Delivered State = "delivered"
	// Dropped: the state that caused it went away before mgmt was free (the ticket was retried, the
	// feature got a new ticket, or the concern was resolved).
	Dropped State = "dropped"
)

// Record is one line of the queue file.
type Record struct {
	TS time.Time `json:"ts"`
	Escalation
	State State `json:"state"`
	// Detail says where it was delivered, or why it was dropped.
	Detail string `json:"detail,omitempty"`
}

// Pending is a queued escalation that hasn't been delivered or dropped.
type Pending struct {
	Escalation
	Queued time.Time
}

// Read returns every record in root's queue, oldest first. A missing queue is empty.
func Read(root string) ([]Record, error) {
	f, err := os.Open(Path(root))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for n := 1; sc.Scan(); n++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var r Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", File, n, err)
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

// Append writes r as one line to root's queue, creating it if needed. A zero TS is set to now.
func Append(root string, r Record) error {
	if r.TS.IsZero() {
		r.TS = time.Now().UTC()
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	path := Path(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// PendingOf returns the escalations recs queue and don't end, in queue order.
func PendingOf(recs []Record) []Pending {
	var out []Pending
	ended := map[string]bool{}
	for _, r := range recs {
		if r.State == Delivered || r.State == Dropped {
			ended[r.Key] = true
		}
	}
	seen := map[string]bool{}
	for _, r := range recs {
		if r.State == Queued && !ended[r.Key] && !seen[r.Key] {
			seen[r.Key] = true
			out = append(out, Pending{Escalation: r.Escalation, Queued: r.TS})
		}
	}
	return out
}

// ReadPending returns root's pending escalations, oldest first (the board shows them).
func ReadPending(root string) ([]Pending, error) {
	recs, err := Read(root)
	if err != nil {
		return nil, err
	}
	return PendingOf(recs), nil
}
