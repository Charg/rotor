package job

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/ticket"
)

// Resolved reports whether job n counts as done for a job that depends on it (blocked_by,
// merges_after): it is done, or it is superseded and every job in its superseded_by is resolved,
// transitively. get returns a job by serial, nil when there is none. A missing job, a superseded
// one with no superseded_by and a cycle of supersessions never resolve; a job reached twice (a
// repeated replacement, or two replacements superseded by the same job) is no cycle.
func Resolved(n int, get func(int) *Job) bool {
	return resolved(n, get, map[int]bool{}, map[int]bool{})
}

// resolved walks the supersessions from n: onPath holds the jobs on the current path (a cycle
// when n is among them), memo the jobs already found resolved.
func resolved(n int, get func(int) *Job, onPath, memo map[int]bool) bool {
	if memo[n] {
		return true
	}
	if onPath[n] {
		return false
	}
	f := get(n)
	switch {
	case f == nil:
		return false
	case f.Status == ticket.Done:
		memo[n] = true
		return true
	case f.Status != ticket.Superseded || len(f.SupersededBy) == 0:
		return false
	}
	onPath[n] = true
	defer delete(onPath, n)
	for _, r := range f.SupersededBy {
		if !resolved(r, get, onPath, memo) {
			return false
		}
	}
	memo[n] = true
	return true
}

// Replacements are the jobs superseded job n is replaced by, followed through replacements that
// are superseded in turn: the jobs a dependent of n really waits on, in order and each once. A
// job that isn't superseded is its own replacement.
func Replacements(n int, get func(int) *Job) []int {
	var out []int
	seen := map[int]bool{}
	var walk func(int)
	walk = func(n int) {
		if seen[n] {
			return
		}
		seen[n] = true
		f := get(n)
		if f == nil || f.Status != ticket.Superseded || len(f.SupersededBy) == 0 {
			out = append(out, n)
			return
		}
		for _, r := range f.SupersededBy {
			walk(r)
		}
	}
	walk(n)
	return out
}

// Getter looks jobs up by serial in jobs, for Resolved and Replacements.
func Getter(jobs []*Job) func(int) *Job {
	by := make(map[int]*Job, len(jobs))
	for _, j := range jobs {
		by[j.Serial] = j
	}
	return func(n int) *Job { return by[n] }
}

// CheckNotSuperseded refuses f's blocked_by or merges_after naming a superseded job: point it at
// the job's replacements instead. jobs are the project's jobs.
func CheckNotSuperseded(f *Job, jobs []*Job) error {
	get := Getter(jobs)
	for _, fd := range []struct {
		name string
		deps []int
	}{{"blocked_by", f.BlockedBy}, {"merges_after", f.MergesAfter}} {
		field := fd.name
		for _, n := range fd.deps {
			if d := get(n); d != nil && d.Status == ticket.Superseded {
				return fmt.Errorf("job %s has %s in its %s, which is superseded by %s: name those instead",
					f.ID(), d.ID(), field, SerialsText(d.SupersededBy))
			}
		}
	}
	return nil
}

// CheckSupersede refuses superseding job serial by by: by must name at least one job, each of
// which exists in jobs and isn't serial itself, and none of whose replacements lead back to it.
func CheckSupersede(serial int, by []int, jobs []*Job) error {
	if len(by) == 0 {
		return fmt.Errorf("job %s: name the jobs that replace it (--by)", FormatSerial(serial))
	}
	get := Getter(jobs)
	for _, n := range by {
		switch {
		case n == serial:
			return fmt.Errorf("job %s can't supersede itself", FormatSerial(serial))
		case get(n) == nil:
			return fmt.Errorf("job %s: no job %s to supersede it with", FormatSerial(serial), FormatSerial(n))
		case slices.Contains(Replacements(n, get), serial):
			return fmt.Errorf("job %s: %s is superseded by it in turn: neither would ever count as done", FormatSerial(serial), FormatSerial(n))
		}
	}
	return nil
}

// SerialsText lists serials as "00119, 00120".
func SerialsText(ns []int) string {
	ids := make([]string, len(ns))
	for i, n := range ns {
		ids[i] = FormatSerial(n)
	}
	return strings.Join(ids, ", ")
}
