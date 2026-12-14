package job

import (
	"fmt"
	"slices"
	"strings"
)

// CheckMergesAfter refuses f's merges_after when it names f itself, a job not in jobs, or a job
// also in f's blocked_by, or when f's blocked_by and merges_after, with every other job's, make
// a cycle back to f. jobs are the project's jobs (Store.Jobs); f's own entry in it, if any, is
// ignored in favour of f.
func CheckMergesAfter(f *Job, jobs []*Job) error {
	byID := map[int]*Job{}
	for _, j := range jobs {
		byID[j.Serial] = j
	}
	byID[f.Serial] = f
	for _, n := range f.MergesAfter {
		switch {
		case n == f.Serial:
			return fmt.Errorf("job %s merges after itself: remove %s from its merges_after", f.ID(), f.ID())
		case byID[n] == nil:
			return fmt.Errorf("job %s merges after %s, which doesn't exist: fix its merges_after", f.ID(), FormatSerial(n))
		case slices.Contains(f.BlockedBy, n):
			return fmt.Errorf("job %s has %s in both blocked_by and merges_after: keep it in one", f.ID(), FormatSerial(n))
		}
	}
	if path := dependencyCycle(f, byID); path != nil {
		ids := make([]string, len(path))
		for i, n := range path {
			ids[i] = FormatSerial(n)
		}
		return fmt.Errorf("job %s's blocked_by and merges_after make a cycle (%s): neither could ever merge",
			f.ID(), strings.Join(ids, " → "))
	}
	return nil
}

// dependsOn is every job j names in blocked_by or merges_after.
func dependsOn(j *Job) []int { return append(slices.Clone(j.BlockedBy), j.MergesAfter...) }

// dependencyCycle returns a path f → ... → f through blocked_by and merges_after, or nil.
func dependencyCycle(f *Job, byID map[int]*Job) []int {
	seen := map[int]bool{}
	var walk func(n int, path []int) []int
	walk = func(n int, path []int) []int {
		path = append(path, n)
		if n == f.Serial && len(path) > 1 {
			return path
		}
		if seen[n] {
			return nil
		}
		seen[n] = true
		j := byID[n]
		if j == nil {
			return nil
		}
		for _, d := range dependsOn(j) {
			if p := walk(d, slices.Clone(path)); p != nil {
				return p
			}
		}
		return nil
	}
	return walk(f.Serial, nil)
}
