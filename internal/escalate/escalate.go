// Package escalate tells the mgmt agent about events that need judgment: a feature that failed,
// a feature whose tickets are all done, a feature whose PR has stalled in review, and a concern an
// agent raised into the inbox. Each escalation is a single line typed into the
// project's mgmt terminal (label rotor.role=mgmt) only when it is ready for input; until then it
// waits in <main>/.rotor/escalations.jsonl.
//
// What to escalate is derived from the feature and ticket files and the event log (Detect), so it
// doesn't matter which code path failed a feature. Each escalation has a key built from the event that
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
	"github.com/Charg/rotor/internal/feature"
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
	// Failed: a feature went to failed. mgmt writes a handoff summary in the feature's spec.
	Failed Event = "failed"
	// FeatureDone: every ticket in a feature is done. mgmt reads the feature's results and proposes
	// an AGENTS.md diff to the human.
	FeatureDone Event = "feature-done"
	// Concern: an agent raised a concern into the inbox. mgmt deduplicates it, groups it into a
	// feature with the human and resolves it with where it went.
	Concern Event = "concern"
	// Stalled: a review feature's open PR sat unchanged for stall_after. mgmt works out why it
	// isn't landing and proposes a fix to the human.
	Stalled Event = "stalled"
)

// StallPrefix starts the event-log detail the review watcher writes (a review → review update) when
// a feature's PR has stalled. Detect turns the last one since the feature went to review into a
// stalled escalation.
const StallPrefix = "stalled: "

// Escalation is one message for mgmt.
type Escalation struct {
	// Key identifies the escalation across passes and restarts: the event, its subject and the
	// time of the transition that caused it (see Detect).
	Key   string `json:"key"`
	Event Event  `json:"event"`
	// Subject is a feature serial (00003) for failed and stalled, a feature directory (rotor-00001) for
	// feature-done, a ticket ID (00004/02) for concern.
	Subject string `json:"subject"`
}

// Line is the message mgmt is sent.
func (e Escalation) Line() string {
	see := "rotor feature show " + e.Subject
	switch e.Event {
	case FeatureDone:
		see = "rotor ticket ls, .scratch/" + e.Subject + "/ and " + ticket.RotorDir + "/results/"
	case Concern:
		see = "rotor ticket show " + e.Subject
	}
	return fmt.Sprintf("rotor: %s %s - see %s", e.Event, e.Subject, see)
}

func (e Escalation) String() string { return string(e.Event) + " " + e.Subject }

// key builds an escalation's key. at is the time of the event-log transition that caused it, as
// written to the log, so it reads back the same after any restart; it tells a feature that fails,
// is retried and fails again apart from the first failure. A zero at (no transition in the log,
// e.g. a hand-edited spec) still gives one stable key.
func key(ev Event, subject string, at time.Time) string {
	return string(ev) + " " + subject + " " + at.UTC().Format(time.RFC3339Nano)
}

// Detect returns the escalations the project's current state calls for, oldest first:
//
//   - failed, for each failed feature, keyed by its last transition into failed;
//   - feature-done, for each other feature whose tickets all parsed and are all done, keyed by the last
//     of their transitions into done. A ticket added later and done again makes a new key;
//   - concern, for each unresolved ticket of the concern inbox, keyed by its creation in the log;
//   - stalled, for each review feature with a stall logged since it went to review, keyed by the
//     last such log entry.
//
// It is pure; Relay compares its keys with the queue to find what is new.
func Detect(store *feature.Store, evs []events.Event) []Escalation {
	last := map[string]time.Time{}    // "<ticket or feature> <to>" -> last transition time
	stalled := map[string]time.Time{} // feature -> last stall logged in its current stay in review
	for _, e := range evs {
		if e.To == string(ticket.Failed) || e.To == string(ticket.Done) || (e.From == "" && e.To == string(ticket.Draft)) {
			last[e.Ticket+" "+e.To] = e.TS
		}
		switch {
		case e.From == string(ticket.Review) && e.To == string(ticket.Review) && strings.HasPrefix(e.Detail, StallPrefix):
			stalled[e.Ticket] = e.TS
		case e.To == string(ticket.Review):
			delete(stalled, e.Ticket)
		}
	}
	type found struct {
		Escalation
		at time.Time
	}
	var out []found
	for _, f := range store.Features {
		if f.Kind == feature.KindInbox {
			// The inbox is never done: each open concern is told to mgmt.
			for _, t := range f.Tickets {
				if t.Status != ticket.Done {
					at := last[t.ID.String()+" "+string(ticket.Draft)]
					s := t.ID.String()
					out = append(out, found{Escalation{key(Concern, s, at), Concern, s}, at})
				}
			}
			continue
		}
		if f.Status == ticket.Failed {
			at := last[f.ID()+" "+string(ticket.Failed)]
			out = append(out, found{Escalation{key(Failed, f.ID(), at), Failed, f.ID()}, at})
			continue // its failure is what mgmt needs to hear, not that its tickets are checked off
		}
		if at, ok := stalled[f.ID()]; ok && f.Status == ticket.Review {
			out = append(out, found{Escalation{key(Stalled, f.ID(), at), Stalled, f.ID()}, at})
		}
		dir := filepath.Base(f.Dir)
		if len(f.Tickets) == 0 || slices.ContainsFunc(store.Problems, func(p ticket.Problem) bool {
			// A ticket that didn't parse may not be done.
			return strings.Contains(filepath.ToSlash(p.Path), "/"+ticket.ScratchDir+"/"+dir+"/")
		}) {
			continue
		}
		var at time.Time
		done := true
		for _, t := range f.Tickets {
			if t.Status != ticket.Done {
				done = false
				break
			}
			if ts := last[t.ID.String()+" "+string(ticket.Done)]; ts.After(at) {
				at = ts
			}
		}
		if done {
			out = append(out, found{Escalation{key(FeatureDone, dir, at), FeatureDone, dir}, at})
		}
	}
	slices.SortStableFunc(out, func(a, b found) int { return a.at.Compare(b.at) })
	res := make([]Escalation, len(out))
	for i, f := range out {
		res[i] = f.Escalation
	}
	return res
}

// State is where a queued escalation stands.
type State string

// Queue states. An escalation is queued once, then ends delivered or dropped.
const (
	Queued    State = "queued"
	Delivered State = "delivered"
	// Dropped: the state that caused it went away before mgmt was free (the feature was retried,
	// or got a new ticket, or the concern was resolved).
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
