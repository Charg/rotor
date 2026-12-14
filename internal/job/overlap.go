package job

import (
	"slices"

	"github.com/Charg/rotor/internal/touches"
)

// Claimed returns the touches globs that hold other jobs back: those the repo's shared_touches
// globs (shared) don't cover (touches.Covered).
func Claimed(globs, shared []string) []string {
	if len(shared) == 0 {
		return globs
	}
	var out []string
	for _, g := range globs {
		if !touches.Covered(g, shared) {
			out = append(out, g)
		}
	}
	return out
}

// Overlap returns mine's claimed globs (Claimed) that overlap one of theirs' claimed globs
// (touches.Overlap), in mine's order without repeats: how two jobs of one repo, whose
// shared_touches are shared, overlap by their declared touches. None means they don't.
func Overlap(mine, theirs, shared []string) []string {
	theirs = Claimed(theirs, shared)
	var out []string
	for _, g := range Claimed(mine, shared) {
		if !slices.Contains(out, g) && slices.ContainsFunc(theirs, func(h string) bool { return touches.Overlap(g, h) }) {
			out = append(out, g)
		}
	}
	return out
}
