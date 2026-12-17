// Package slot hands out numbered slots to worktrees.
//
// A slot is an integer from the project's [slots] range (config.Slots) and nothing more: what it
// means (a port block, a database, a Compose project) is the project's business, through
// ROTOR_SLOT in its setup and teardown hooks and its agents' environment. A slot belongs to a
// worktree: it is claimed before the worktree's setup runs and released after its teardown. Each
// claim is a record, state/slots/<n>.json, created exclusively so two claimants can never hold one
// slot. The package imports no rotor package but home: callers wire the busy probe (hook.Run).
package slot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Charg/rotor/internal/home"
)

// Env names a worktree's slot in its hooks' and agents' environment.
const Env = "ROTOR_SLOT"

// Dir is the slot records' directory under the state directory.
const Dir = "slots"

// ErrNone means every slot in the range is claimed or busy.
var ErrNone = errors.New("no free slot")

// ErrClaimed means a slot already has a record.
var ErrClaimed = errors.New("slot already claimed")

// Record is a claimed slot: what holds it.
type Record struct {
	Slot int `json:"slot"`
	// Repo is the name of the project's repo the worktree belongs to.
	Repo string `json:"repo"`
	// Worktree is the worktree that holds the slot.
	Worktree string `json:"worktree"`
	// Job is the serial of the job the worktree is for.
	Job string `json:"job"`
}

// BusyFunc reports whether slot n is in use on this machine by anything rotor's records don't
// know (another checkout, a stack left running). An error counts as busy: two environments on
// one slot are worse than waiting.
type BusyFunc func(ctx context.Context, n int) (bool, error)

// Path is slot n's record in data's state directory.
func Path(data string, n int) string {
	return filepath.Join(data, home.State, Dir, strconv.Itoa(n)+".json")
}

// Free returns the lowest slot of min..max that is neither in claimed nor busy (busy may be nil:
// only the records count). Claimed slots are skipped first, since busy usually runs a command. It
// returns ErrNone when none is free.
func Free(ctx context.Context, minSlot, maxSlot int, claimed []int, busy BusyFunc) (int, error) {
	for n := minSlot; n <= maxSlot; n++ {
		if slices.Contains(claimed, n) {
			continue
		}
		if busy != nil {
			if b, err := busy(ctx, n); err != nil || b {
				if ctx.Err() != nil {
					return 0, ctx.Err()
				}
				continue
			}
		}
		return n, nil
	}
	return 0, fmt.Errorf("%w in %d..%d", ErrNone, minSlot, maxSlot)
}

// FreeCount counts the slots of min..max neither claimed nor busy, stopping at limit (no limit
// when limit <= 0): how many worktrees could get one now.
func FreeCount(ctx context.Context, minSlot, maxSlot int, claimed []int, busy BusyFunc, limit int) int {
	n := 0
	for s := minSlot; s <= maxSlot && (limit <= 0 || n < limit); s++ {
		if slices.Contains(claimed, s) {
			continue
		}
		if busy != nil {
			if b, err := busy(ctx, s); err != nil || b {
				continue
			}
		}
		n++
	}
	return n
}

// Claim writes r's record, failing with ErrClaimed when slot r.Slot already has one. The record
// appears whole or not at all (written aside, then linked into place).
func Claim(data string, r Record) error {
	if r.Slot < 1 {
		return fmt.Errorf("slot %d: must be at least 1", r.Slot)
	}
	path := Path(data, r.Slot)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".claim-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("slot %d: %w", r.Slot, ErrClaimed)
		}
		return err
	}
	return nil
}

// Take claims the lowest free slot of min..max for r (its Slot is set), retrying past a slot
// someone else claimed meanwhile. It returns ErrNone when none is free.
func Take(ctx context.Context, data string, minSlot, maxSlot int, busy BusyFunc, r Record) (Record, error) {
	for {
		recs, err := List(data)
		if err != nil {
			return Record{}, err
		}
		n, err := Free(ctx, minSlot, maxSlot, Numbers(recs), busy)
		if err != nil {
			return Record{}, err
		}
		r.Slot = n
		err = Claim(data, r)
		if !errors.Is(err, ErrClaimed) {
			return r, err
		}
	}
}

// Release removes slot n's record. A slot with none is no error.
func Release(data string, n int) error {
	err := os.Remove(Path(data, n))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// List returns the claimed slots' records in slot order. A record that doesn't parse is still
// listed, by its file's number, so its slot stays claimed.
func List(data string) ([]Record, error) {
	dir := filepath.Join(data, home.State, Dir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		n, err := strconv.Atoi(name)
		if !ok || err != nil || e.IsDir() {
			continue
		}
		r := Record{Slot: n}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			_ = json.Unmarshal(b, &r)
		}
		r.Slot = n
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Record) int { return a.Slot - b.Slot })
	return out, nil
}

// Numbers are the records' slots.
func Numbers(recs []Record) []int {
	out := make([]int, len(recs))
	for i, r := range recs {
		out[i] = r.Slot
	}
	return out
}

// Find returns the record of the slot worktree holds, compared symlink-resolved.
func Find(recs []Record, worktree string) (Record, bool) {
	for _, r := range recs {
		if samePath(r.Worktree, worktree) {
			return r, true
		}
	}
	return Record{}, false
}

// Of returns the slot worktree holds in data's records, 0 when it holds none (or they can't be
// read).
func Of(data, worktree string) int {
	recs, err := List(data)
	if err != nil {
		return 0
	}
	r, _ := Find(recs, worktree)
	return r.Slot
}

// samePath reports whether a and b name the same path, compared absolute and symlink-resolved.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	clean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	return a == b || clean(a) == clean(b)
}
