package doctor

import (
	"context"
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/config"
)

// StaleFix is how to list and remove stale worktrees.
const StaleFix = "list them with `rotor reap --stale`; `rotor reap --stale --yes` removes the safe ones"

// StaleCount is how many stale items of one kind a project has, and how many of them are unsafe.
type StaleCount struct {
	// Noun names N items of the kind: "job leftovers", "orphan worktree".
	Noun      string
	N, Unsafe int
}

// Stale is what the stale worktrees check reads: the counts by kind (only kinds with items), and
// whether terminals were left out for want of a core.
type Stale struct {
	Counts      []StaleCount
	NoTerminals bool
	// OrphanSlots are the slots whose record is stale (worktree gone): CheckSlots reports them,
	// so Counts leaves them out.
	OrphanSlots []int
}

// StaleFinder finds a project's stale worktrees (cmd/rotor runs reconcile.Stale, which doctor
// can't import), cfg being a repo of it; core is nil when doctor has none. It changes nothing.
type StaleFinder func(ctx context.Context, cfg config.Config, core Core) (Stale, error)

// CheckStale is the stale worktrees check: pass with nothing stale, else warn with the count of
// each kind ("2 job leftovers, 1 orphan worktree (1 unsafe)") and StaleFix. Without a core it
// says terminals weren't checked; a finder's error is a warning, never a failure.
func CheckStale(s Stale, err error) Result {
	r := Result{Name: "stale worktrees"}
	if err != nil {
		r.Level, r.Detail, r.Fix = Warn, "can't look for them: "+err.Error(), "run `rotor reap --stale` to see why"
		return r
	}
	var parts []string
	for _, c := range s.Counts {
		if c.N == 0 {
			continue
		}
		p := fmt.Sprintf("%d %s", c.N, c.Noun)
		if c.Unsafe > 0 {
			p += fmt.Sprintf(" (%d unsafe)", c.Unsafe)
		}
		parts = append(parts, p)
	}
	r.Detail = "none"
	if len(parts) > 0 {
		r.Level, r.Detail, r.Fix = Warn, strings.Join(parts, ", "), StaleFix
	}
	if s.NoTerminals {
		r.Detail += "; terminals not checked (no herdr core)"
	}
	return r
}
