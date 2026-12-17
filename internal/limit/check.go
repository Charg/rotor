package limit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/home"
)

// TurnsFile records, per agent terminal, the last idle turn Check read its transcript for and what
// it found, relative to the data directory: a restart never checks the same turn twice.
const TurnsFile = home.State + "/limit-turns.json"

// TurnsPath is TurnsFile under data.
func TurnsPath(data string) string { return filepath.Join(data, TurnsFile) }

// Turn is one terminal's last checked turn.
type Turn struct {
	Turn uint64 `json:"turn"`
	// Refused is the refusal that turn ended on; nil when it ended on none.
	Refused *cost.Refused `json:"refused,omitempty"`
}

// LoadTurns reads the checked turns, by terminal; a missing file is empty.
func LoadTurns(data string) (map[string]Turn, error) {
	b, err := os.ReadFile(TurnsPath(data))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Turn{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]Turn{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", TurnsFile, err)
	}
	return out, nil
}

// saveTurns writes the checked turns, only when their content changes.
func saveTurns(data string, turns map[string]Turn) error {
	b, err := json.MarshalIndent(turns, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := TurnsPath(data)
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

// Check reports the API refusal agent a's idle turn a.Turn ended on, reading its session's
// transcript (cost.Refusal) the first time that turn is checked and the recorded answer after, and
// raises the hold (Raise) for a refusal that is one (IsHold). An agent with no session, or whose
// transcript is gone, ended on no refusal. It is the one place an idle agent's turn is read: the
// reconciler calls it for every agent terminal that went idle, and grading and review call it
// before counting an idle agent with no output as unusable.
func Check(data string, a Agent, b Backoff, now time.Time) (cost.Refused, bool, error) {
	turns, err := LoadTurns(data)
	if err != nil {
		return cost.Refused{}, false, err
	}
	if t, ok := turns[a.Terminal]; ok && t.Turn == a.Turn {
		if t.Refused == nil {
			return cost.Refused{}, false, nil
		}
		return *t.Refused, true, nil
	}
	// A resumed agent's turn up to its resume note is the one already acted on: only the turn
	// after it is read.
	if s, err := Read(data); err == nil {
		if i := indexOf(s.Resumed, a.Terminal); i >= 0 && a.Turn <= s.Resumed[i].Turn {
			return cost.Refused{}, false, nil
		}
	}
	r, ok, err := read(a.Session)
	if err != nil {
		return cost.Refused{}, false, err
	}
	t := Turn{Turn: a.Turn}
	if ok {
		t.Refused = &r
		// Raise before the turn is recorded: a failure leaves it to check again.
		if _, err := Raise(data, r, a, b, now); err != nil {
			return r, true, err
		}
	}
	if err := watch(data, a, r, ok, now); err != nil {
		return r, ok, err
	}
	turns[a.Terminal] = t
	return r, ok, saveTurns(data, turns)
}

// read is the refusal session's transcript ends on.
func read(session string) (cost.Refused, bool, error) {
	if session == "" {
		return cost.Refused{}, false, nil
	}
	path, err := cost.Find(session)
	if errors.Is(err, cost.ErrNoTranscript) {
		return cost.Refused{}, false, nil
	}
	if err != nil {
		return cost.Refused{}, false, err
	}
	return cost.Refusal(path)
}

// Prune forgets the checked turns, and the resumed agents (State.Resumed), of terminals keep says
// are gone.
func Prune(data string, keep func(terminal string) bool) error {
	if s, err := Read(data); err == nil && slices.ContainsFunc(s.Resumed, func(a Agent) bool { return !keep(a.Terminal) }) {
		if _, err := update(data, func(s *State) error {
			s.Resumed = slices.DeleteFunc(s.Resumed, func(a Agent) bool { return !keep(a.Terminal) })
			return nil
		}); err != nil {
			return err
		}
	}
	turns, err := LoadTurns(data)
	if err != nil {
		return err
	}
	n := len(turns)
	maps.DeleteFunc(turns, func(term string, _ Turn) bool { return !keep(term) })
	if len(turns) == n {
		return nil
	}
	return saveTurns(data, turns)
}
